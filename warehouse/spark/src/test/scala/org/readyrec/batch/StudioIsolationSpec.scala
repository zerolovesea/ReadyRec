package org.readyrec.batch

import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.databind.node.ObjectNode
import java.nio.file.{Files,Paths}
import org.apache.spark.sql.SparkSession
import org.apache.spark.sql.functions._
import scala.util.Try

/** Differential checks against a small in-memory, tie-aware metric reference.
  * Production code never collects the observations used in this fixture. */
object StudioIsolationSpec {
  final case class Sample(id:String,split:String,time:Long,known:Long,label:Double,weight:Double,x:Seq[Double])
  private def config(budget:Int=11):ObjectNode={
    val c=new ObjectMapper().createObjectNode().put("algorithm","isolation_forest")
    val p=c.putObject("params").put("seed",42).put("timeout",900)
    p.putObject("forest").put("trees",24).put("depth",7).put("min_leaf",1)
      .put("max_samples",128).put("row_fraction",0.85).put("column_fraction",0.75)
      .put("bootstrap",false).put("permutation",false).put("patience",0)
      .put("review_budget",budget).put("contamination",0.1)
    c
  }

  private def close(a:Double,b:Double):Unit=require(math.abs(a-b)<1e-10,"measured "+a+" expected "+b)
  private def check(rows:Seq[Sample],scores:Map[String,Double],metrics:Map[String,Double]):Unit={
    val cut=metrics("model/threshold")
    Seq("train","valid","test").foreach{k=>
      val selected=rows.filter(r=>r.split==k && r.weight>0)
      val sorted=selected.sortBy(r=>(-scores(r.id),r.id))
      val n=selected.length
      def q(f:Double):Double=scores(sorted(n-math.ceil(n*f).toInt).id)
      def m(name:String):Double=metrics(k+"/"+name)
      val flagged=selected.filter(r=>scores(r.id)>cut)
      close(m("flag_rate"),flagged.length.toDouble/n)
      close(m("mean_score"),selected.map(r=>scores(r.id)).sum/n)
      if(k=="train"){
        require(cut==q(0.90) && sorted.exists(r=>scores(r.id)==cut))
      }else{
        val pos=selected.map(_.label).sum
        val hits=sorted.take(11).map(_.label).sum
        val found=flagged.map(_.label).sum
        val ap=selected.groupBy(r=>scores(r.id)).map{case(score,group)=>
          val above=selected.filter(r=>scores(r.id)>=score)
          group.map(_.label).sum/pos*above.map(_.label).sum/above.length
        }.sum
        close(m("p50"),q(0.50));close(m("p95"),q(0.95))
        close(m("recall@11"),hits/pos);close(m("precision@11"),hits/11)
        close(m("average_precision"),ap);close(m("recall"),found/pos)
        if(flagged.nonEmpty)close(m("precision"),found/flagged.length)
        require(m("review_count")==11 && sorted.groupBy(r=>scores(r.id)).exists(_._2.length>1))
      }
    }
  }

  def main(args:Array[String]):Unit={
    val spark=SparkSession.builder().getOrCreate()
    val sc=spark.sparkContext
    require(sc.master.startsWith("local[") && sc.hadoopConfiguration.get("fs.defaultFS")=="file:///")
    sc.setLogLevel("ERROR")
    import spark.implicits._
    val work=Paths.get(args.head)
    val root=work.resolve("isolation")
    val uri=root.toUri.toString
    def other(k:String):String=work.resolve(k).toUri.toString
    try{
      val source=(0 until 1200).map{i=>
        val fold=if(i<1000)"train" else if(i<1100)"valid" else "test"
        val x=if(i%23==0)10.0 else (i%20)/20.0
        val y=if(i%23==0 || i%11==0)1.0 else 0.0
        Sample((i+1).toString,fold,i,i,y,if(i%50==0)0.0 else 1.0,Seq(x,x*x,1.0))
      }
      val data=source.toDF().repartition(4).cache()
      val cfg=config()
      val metrics=StudioModels.train(spark,data,cfg,uri)
      require(metrics("train/rows")==1000 && metrics("valid/rows")==100 && metrics("test/rows")==100)
      require(metrics("train/samples")==128 && metrics("train/trees")==24 && metrics.values.forall(java.lang.Double.isFinite))
      val pred=StudioModels.predict(spark,data,cfg,uri)
      require(pred.columns.toSeq==Seq("subject","item","reason","rank","score"))
      val cut=metrics("model/threshold")
      val output=pred.collect()
      val scores=output.map{r=>
        val score=r.getDouble(4)
        require(score>0 && score<=1 && r.getString(1).isEmpty && r.getInt(3)==1)
        require(r.getString(2)==(if(score>cut)"ANOMALY" else "INLIER"))
        r.getString(0)->score
      }.toMap
      require(output.length==source.length && scores.size==source.length)
      check(source,scores,metrics)

      // Same positive-weight feature population, different labels, source
      // partitions and excluded features. The tree bytes must be identical.
      val blind=config(0)
      val changed=source.reverse.map{r=>
        r.copy(label=0.0,x=if(r.weight==0)Seq(1e6,1e6,1e6) else r.x)
      }.toDF().repartition(3)
      val plain=StudioModels.train(spark,changed,blind,other("blind"))
      require(plain("model/threshold")==cut && !plain.contains("test/precision@11") &&
        !plain.contains("test/average_precision") && !plain.contains("test/review_count"))
      val binary=root.resolve("model.bin")
      val bytes=Files.readAllBytes(binary)
      require(bytes.sameElements(Files.readAllBytes(work.resolve("blind/model.bin"))))
      val checkBlind=StudioModels.predict(spark,data,blind,other("blind")).collect()
      require(checkBlind.forall(r=>r.getDouble(4)==scores(r.getString(0))))
      require(Try(StudioModels.train(spark,data,cfg,uri)).isFailure)
      require(Try(StudioModels.predict(spark,data,blind,uri)).isFailure)
      Seq("trees"->101,"depth"->11,"min_leaf"->2,"max_samples"->1025,"review_budget"->100001).foreach{case(key,n)=>
        val bad=config()
        bad.get("params").get("forest").asInstanceOf[ObjectNode].put(key,n)
        require(Try(StudioModels.train(spark,data,bad,other("bad-"+key))).isFailure)
      }
      val bootstrap=config()
      bootstrap.get("params").get("forest").asInstanceOf[ObjectNode].put("bootstrap",true)
      require(Try(StudioModels.train(spark,data,bootstrap,other("bootstrap"))).isFailure)
      val late=data.withColumn("known",when(col("split")==="train",lit(1001L)).otherwise(col("known")))
      require(Try(StudioModels.train(spark,late,cfg,other("late"))).isFailure)
      val same=data.withColumn("x",array(lit(42.0)))
      require(Try(StudioModels.train(spark,same,cfg,other("constant"))).isFailure)
      require(!Files.exists(work.resolve("constant/manifest.json")))
      bytes(10)=(bytes(10)^1).toByte
      Files.write(binary,bytes)
      require(Try(StudioModels.predict(spark,data,cfg,uri)).isFailure)
      data.unpersist(true)
      println("VERIFIED isolation_forest rows="+output.length+" metrics="+metrics)
    }finally spark.stop()
  }
}
