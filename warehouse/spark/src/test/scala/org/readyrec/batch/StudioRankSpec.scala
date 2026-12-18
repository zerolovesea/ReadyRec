package org.readyrec.batch

import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import com.fasterxml.jackson.databind.node.ObjectNode
import org.apache.spark.sql.SparkSession
import org.apache.spark.sql.functions._
import java.nio.file.{Files,Paths}

/** Standalone local regression. No YARN, site configuration or external service. */
object StudioRankSpec {
  case class Sample(id:String,user:String,item:String,group:String,split:String,time:Long,
    known:Long,label:Double,weight:Double,x:Seq[Double])
  val json=new ObjectMapper()
  def config(alg:String):JsonNode={
    val c=json.createObjectNode()
    c.put("algorithm",alg)
    c.put("feature_version","demo")
    c.put("version_name","v1")
    c.put("name","movie")
    val p=c.putObject("params")
    if(!Set("linear","logistic","mlp","fm")(alg)){
      p.put("top_k",3);p.put("pool",10);p.put("group_limit",1)
      if(alg=="hybrid" || alg.startsWith("rank_"))p.putArray("routes").add("popular").add("content")
    }
    if(alg.endsWith("mlp"))p.putArray("hidden").add(16).add(8)
    if(alg.endsWith("fm"))p.put("factors",4)
    if(Set("linear","logistic","rank_lr","mlp","rank_mlp","fm","rank_fm")(alg)){
      p.put("epochs",if(alg.endsWith("mlp"))30 else 5);p.put("learning_rate",.12);p.put("l2",.001);p.put("tolerance",.00001)
      p.put("intercept",true)
      if(alg=="linear")p.put("loss","mse")
      else{
        p.put("loss","bce");p.put("seed",42);p.put("threshold",.5);p.put("positive_weight",1.0)
        p.put("negative_ratio",0)
      }
    }
    c
  }
  def main(args:Array[String]):Unit={
    val spark=SparkSession.builder().getOrCreate()
    require(spark.sparkContext.master.startsWith("local["),"only local test")
    spark.sparkContext.setLogLevel("ERROR")
    import spark.implicits._
    val dir=Paths.get(args.head)
    val data=(for(u<-0 until 24; i<-0 until 12)yield{
      val item=(u+i)%20
      val t=i.toLong
      val split=if(i<8)"train"else if(i<10)"valid"else "test"
      val x=if((i+u)%3==0) -2.0 else 1.0
      val y=if(x>0)1.0 else 0.0
      Sample("s"+u+"_"+i,"u"+u,"m"+item,"g"+item%4,split,t,t,y,1.0,Seq(x,i.toDouble))
    }).toDF().cache()
    val algorithms=if(args.length==1)Seq("rank_lr","popular","content","itemcf","hybrid","logistic","linear","mlp","rank_mlp","fm","rank_fm")else args.drop(1).toSeq
    try{
      // Numerical differentiation covers every dense bias, weight and FM factor.
      for (net<-Seq(StudioNetwork(3,Vector(6,3),0),StudioNetwork(3,Vector.empty,4))) {
        val pass=new net.Pass
        val x=Array(-0.7,0.1,0.8)
        val weights=net.initial(7)
        // Avoid a ReLU kink at zero, where the symmetric numerical derivative
        // has no unique analytic counterpart. Exercise both sides of the gate.
        for(j<-weights.indices if net.bias(j))weights(j)=if(j%3==0)0.77 else -0.19
        val g=new Array[Double](weights.length)
        pass.forward(x,weights)
        pass.backward(1.0,weights,g,true)
        weights.indices.foreach{j=>
          val v=weights(j)
          weights(j)=v+1e-6
          val a=pass.forward(x,weights)
          weights(j)=v-1e-6
          val b=pass.forward(x,weights)
          weights(j)=v
          require(math.abs(g(j)-(a-b)/2e-6)<1e-6,s"gradient mismatch $net $j: ${g(j)} vs ${(a-b)/2e-6}")
        }
      }
      algorithms.foreach{alg=>
        val model=dir.resolve(alg).toUri.toString
        val c=config(alg)
        val metrics=StudioModels.train(spark,data,c,model)
        require(metrics.values.forall(java.lang.Double.isFinite))
        val scored=StudioModels.predict(spark,data,c,model)
        require(scored.columns.toSeq==Seq("subject","item","reason","rank","score"))
        val result=scored.collect()
        if(Set("logistic","linear","mlp","fm")(alg)){
          require(result.length==288 && result.forall(_.getString(1).isEmpty))
          if(alg!="linear")require(metrics("test/auc")>.9)
          else require(metrics("test/rmse")<.5)
        }else{
          val grouped=result.groupBy(_.getString(0))
          require(grouped.size==24)
          grouped.foreach{case(user,rows)=>
            val known=(0 until 12).map(i=>(user.drop(1).toInt+i)%20).toSet
            require(rows.length<=3)
            val rec=rows.filter(_.getInt(3)>0)
            require(rec.map(_.getInt(3)).sorted.toList==(1 to rec.length).toList)
            val items=rec.map(_.getString(1).drop(1).toInt)
            require(!items.exists(known) && items.map(_%4).distinct.length==items.length)
          }
          require(metrics("test/subjects")>0)
          if(alg=="rank_lr")require(metrics("train/dimensions")==11)
        }
        val modelPath=dir.resolve(alg).resolve("model.bin")
        val raw=Files.readAllBytes(modelPath)
        if(alg=="rank_lr"){
          // Held-out label changes must not affect the sealed coefficients or catalog.
          val changed=data.withColumn("label",when(col("split")==="train",col("label")).otherwise(lit(1.0)-col("label")))
          val isolated=dir.resolve("held-out")
          StudioModels.train(spark,changed,c,isolated.toUri.toString)
          val other=Files.readAllBytes(isolated.resolve("model.bin"))
          // The same integer-valued fixture has an identical catalog. The
          // ordering of floating-point tree aggregates may vary by a few ulps.
          val offset=raw.length-8*(3*metrics("train/dimensions").toInt+1)
          require(raw.length==other.length && raw.take(offset).sameElements(other.take(offset)))
          val a=java.nio.ByteBuffer.wrap(raw)
          val b=java.nio.ByteBuffer.wrap(other)
          require((offset until raw.length by 8).forall(i=>math.abs(a.getDouble(i)-b.getDouble(i))<1e-12))
          val full=(0 until 20).map(i=>Sample(i.toString,"watched","m"+i,"g"+i%4,"test",i,i,1.0,1.0,Seq(0.0,0.0))).toDF()
          val empty=StudioModels.predict(spark,full,c,model).collect()
          require(empty.length==1 && empty.head.getInt(3)==0 && empty.head.getString(2)=="NO_CANDIDATE")
          val altered=config(alg)
          altered.get("params").asInstanceOf[ObjectNode].put("top_k",2)
          require(scala.util.Try(StudioModels.predict(spark,data,altered,model)).isFailure)
          require(scala.util.Try(StudioModels.train(spark,data,c,model)).isFailure)
        }
        raw(0)=(raw(0)^1).toByte
        Files.write(modelPath,raw)
        require(scala.util.Try(StudioModels.predict(spark,data,c,model)).isFailure)
        println("VERIFIED "+alg+" rows="+result.length+" "+metrics)
      }
      val configWithCap=config("logistic")
      configWithCap.get("params").asInstanceOf[ObjectNode].put("negative_ratio",1).put("positive_weight",2.0)
      val sampled=StudioModels.train(spark,data.withColumn("label",lit(1.0)-col("label")),
        configWithCap,dir.resolve("capped").toUri.toString)
      require(sampled("train/negatives")==64 && sampled("train/positives")==64 &&
        sampled("train/weight")==192)
      import StudioRankMath._
      val examples=spark.sparkContext.parallelize(Seq(
        Event("1","a","","",0,0,2,1,3,Array(1.0)),Event("2","b","","",0,0,2,0,1,Array(0.0))))
      val tied=evaluate(examples,Linear(Array(0.0),Array(1.0),Array(0.0,0.0),true),options(config("logistic")))
      require(tied("auc")==0.5 && tied("accuracy")==0.75)
      val impossible=config("hybrid")
      impossible.get("params").asInstanceOf[ObjectNode].putArray("routes").add("popular").add("popular")
      require(scala.util.Try(options(impossible)).isFailure)
      val oversized=config("rank_lr")
      oversized.get("params").asInstanceOf[ObjectNode].put("epochs",201)
      require(scala.util.Try(options(oversized)).isFailure)
      require(scala.util.Try(StudioModels.train(spark,data.withColumn("known",lit(99L)),config("popular"),dir.resolve("late").toUri.toString)).isFailure)
      require(scala.util.Try(StudioModels.train(spark,data,config("unknown"),dir.resolve("unknown").toUri.toString)).isFailure)
      println("VERIFIED negative sampling, ties, delayed labels, invalid routes, resource caps and held-out isolation")
    } finally spark.stop()
  }
}
