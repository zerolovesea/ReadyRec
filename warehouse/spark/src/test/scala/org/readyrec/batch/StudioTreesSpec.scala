package org.readyrec.batch

import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.databind.node.ObjectNode
import java.nio.file.{Files,Paths}
import org.apache.spark.sql.SparkSession
import org.apache.spark.sql.functions._
import scala.util.Try

/** End-to-end dispatch through StudioModels, using entirely synthetic data. */
object StudioTreesSpec {
  private def config(algorithm:String):ObjectNode={
    val c=new ObjectMapper().createObjectNode().put("algorithm",algorithm)
    val p=c.putObject("params").put("seed",42).put("timeout",900)
    if(algorithm=="kmeans")p.put("clusters",2).put("epochs",10).put("tolerance",0.0001)
    else {
      p.putObject("forest").put("trees",7).put("depth",4).put("min_leaf",1)
        .put("max_samples",100).put("row_fraction",1.0).put("column_fraction",1.0)
        .put("bootstrap",true).put("permutation",false).put("patience",0)
      if(algorithm=="forest_classifier"){
        p.put("loss","bce").put("threshold",0.5).put("positive_weight",3.0).put("negative_ratio",1)
      }else p.put("loss","mse")
    }
    c
  }
  def main(args:Array[String]):Unit={
    val spark=SparkSession.builder().getOrCreate()
    val sc=spark.sparkContext
    require(sc.master.startsWith("local[") && sc.hadoopConfiguration.get("fs.defaultFS")=="file:///")
    sc.setLogLevel("ERROR")
    import spark.implicits._
    val work=Paths.get(args.head)
    try {
      Seq("forest_classifier","forest_regressor","kmeans").foreach{alg=>
        val cfg=config(alg)
        require(StudioTrees.supports(cfg))
        val root=work.resolve(alg)
        val uri=root.toUri.toString
        val data=(0 until 240).map{i=>
          val fold=if(i<180)"train" else if(i<210)"valid" else "test"
          val positive=i%3==0
          val x=if(positive)3.0 else -2.0
          val y=if(alg=="forest_regressor")2*x+1 else if(positive)1.0 else 0.0
          StudioFeatures.FeatureRow((i+1).toString,"","","",fold,i,i,y,
            if(positive)2.0 else 0.5,Seq(x,(i%7)*0.01))
        }.toDF().cache()
        val metrics=StudioModels.train(spark,data,cfg,uri)
        require(metrics("train/rows")==180 && metrics("valid/rows")==30 && metrics("test/rows")==30)
        require(metrics.values.forall(java.lang.Double.isFinite))
        if(alg=="kmeans"){
          require(metrics("train/clusters")==2 && metrics("test/mean_distance")<0.1)
        }else{
          require(metrics("train/trees")==7 && metrics("train/importance_0")>0.95)
          if(alg=="forest_classifier"){
            require(metrics("train/positives")==60 && metrics("train/negatives")==60 && metrics("train/weight")==390)
            require(metrics("test/auc")==1 && metrics("test/accuracy")==1)
          }else require(metrics("test/rmse")<0.001)
        }
        val scored=StudioModels.predict(spark,data,cfg,uri)
        require(scored.columns.toSeq==Seq("subject","item","reason","rank","score"))
        val rows=scored.collect()
        require(rows.length==240 && rows.forall(r=>r.getString(1)=="" && r.getInt(3)==1 && java.lang.Double.isFinite(r.getDouble(4))))
        require(rows.map(_.getString(0)).toSet==(1 to 240).map(_.toString).toSet)
        if(alg=="kmeans")require(rows.map(_.getDouble(4)).toSet==Set(1.0,2.0))
        require(Try(StudioModels.train(spark,data,cfg,uri)).isFailure)
        val altered=config(alg)
        altered.path("params").asInstanceOf[ObjectNode].put("seed",7)
        require(Try(StudioModels.predict(spark,data,altered,uri)).isFailure)
        val corrupt=root.resolve("native").resolve("extra.bin")
        Files.write(corrupt,Array[Byte](1,2,3))
        require(Try(StudioModels.predict(spark,data,cfg,uri)).isFailure)
        data.unpersist(true)
        println("VERIFIED "+alg+" rows="+rows.length+" metrics="+metrics)
      }
      val invalid=config("forest_classifier")
      invalid.get("params").get("forest").asInstanceOf[ObjectNode].put("permutation",true)
      require(Try(StudioModels.train(spark,spark.emptyDataFrame,invalid,work.resolve("bad").toUri.toString)).isFailure)
    }finally spark.stop()
  }
}
