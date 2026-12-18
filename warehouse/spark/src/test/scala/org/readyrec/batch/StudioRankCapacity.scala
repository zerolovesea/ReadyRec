package org.readyrec.batch

import java.nio.file.Paths
import com.fasterxml.jackson.databind.node.ObjectNode
import org.apache.spark.sql.SparkSession
import org.apache.spark.sql.functions._

/** Offline, opt-in capacity check against the public projection already
  * validated by StudioFeatures. Only files under the supplied work directory
  * are created. The caller chooses which of 1, 10 or 18 copies to exercise. */
object StudioRankCapacity {
  def main(args:Array[String]):Unit={
    require(args.length>=4 && args(0).startsWith("file:"))
    val spark=SparkSession.builder().master("local[2]").getOrCreate()
    spark.sparkContext.setLogLevel("WARN")
    spark.conf.set("spark.readyrec.studio.featureDigest",args(1))
    val dir=Paths.get(args(2))
    val cfg=StudioRankSpec.config("rank_lr")
    val params=cfg.get("params").asInstanceOf[ObjectNode]
    val v2=args(3)=="v2"
    params.put("top_k",20).put("pool",if(v2)30 else 100).put("group_limit",5)
    if(v2)params.put("learning_rate",.1).put("tolerance",.0001)
    val sizes=args.drop(if(v2)4 else 3)
    require(sizes.nonEmpty)
    try sizes.foreach{copies=>
      val n=copies.toInt
      val featurePath=dir.resolve("features-"+n).toUri.toString
      val modelPath=dir.resolve("model-"+n).toUri.toString
      val start=System.nanoTime()
      val prepared=StudioFeatures.run(spark,args(0),n)
      try prepared.write.parquet(featurePath) finally prepared.unpersist(true)
      val data=spark.read.parquet(featurePath)
      val train=System.nanoTime()
      val metrics=StudioModels.train(spark,data,cfg,modelPath)
      require(metrics("index/subjects")==943*n && metrics("test/subjects")>0)
      require(metrics("train/input_width")== (if(v2)5 else 4))
      require(metrics("train/dimensions")== (if(v2)20 else 17))
      val predict=System.nanoTime()
      val result=StudioModels.predict(spark,data,cfg,modelPath).cache()
      val cover=result.groupBy("subject").agg(count("*").as("n"),countDistinct("item").as("d"),
        countDistinct("rank").as("r"),min("rank").as("lo"),max("rank").as("hi"))
      val ok=col("n")===col("d") && col("n")===col("r") && col("hi")<=20 &&
        ((col("lo")===1 && col("hi")===col("n")) || (col("hi")===0 && col("n")===1))
      val row=cover.agg(count("*"),sum("hi"),sum(when(col("hi")===0,1).otherwise(0)),
        min(when(ok,1).otherwise(0)),sum(when(col("hi")<20,1).otherwise(0))).head()
      require(row.getLong(0)==943*n && row.getInt(3)==1)
      val known=data.select(col("user").as("subject"),col("item"))
      val catalog=data.where(col("split")==="train").select("item","group").distinct()
      val items=result.where(col("rank")>0)
      require(items.where(!col("score").between(0.0,1.0) || col("reason")=!="RANK_LR").count()==0)
      require(items.join(known,Seq("subject","item"),"left_semi").count()==0)
      val classes=items.join(broadcast(catalog),Seq("item"),"left").groupBy("subject","group").count()
      require(classes.where(col("group").isNull || col("count")>5).count()==0)
      result.unpersist(true)
      val end=System.nanoTime()
      println("VERIFIED MovieLens n="+n+" subjects="+row.getLong(0)+" results="+row.getLong(1)+
        " empty="+row.getLong(2)+" under_k="+row.getLong(4)+" prepare_ms="+(train-start)/1000000+
        " train_ms="+(predict-train)/1000000+" predict_verify_ms="+(end-predict)/1000000+" "+metrics)
    } finally spark.stop()
  }
}
