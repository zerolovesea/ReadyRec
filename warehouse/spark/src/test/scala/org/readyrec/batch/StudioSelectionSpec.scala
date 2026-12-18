package org.readyrec.batch

import java.nio.file.Paths
import com.fasterxml.jackson.databind.ObjectMapper
import org.apache.spark.sql.SparkSession

object StudioSelectionSpec {
  def main(args:Array[String]):Unit={
    val spark=SparkSession.builder().getOrCreate()
    require(spark.sparkContext.master.startsWith("local["))
    spark.sparkContext.setLogLevel("ERROR")
    import spark.implicits._
    try {
      val frame=(Seq(
        ("train",0.0,Seq(99.0,1.0,11.0,0.0)),
        ("train",2.0,Seq(1.0,1.0,3.0,0.0)),
        ("train",1.0,Seq(2.0,1.0,6.0,1.0)),
        ("train",2.0,Seq(3.0,1.0,9.0,0.0)),
        ("valid",5.0,Seq(8.0,0.0,11.0,6.0)),
        ("test",1.0,Seq(4.0,5.0,1.0,1.0))
      )).toDF("split","weight","x").repartition(4)
      for(algorithm<-Seq("variance","correlation")){
        val config=new ObjectMapper().createObjectNode().put("algorithm",algorithm)
        config.putObject("params").put("variance",0.0).put("correlation",if(algorithm=="correlation")0.8 else 0.0)
        config.putArray("order").add(2).add(0).add(1).add(3)
        val stats=StudioSelection.train(spark,frame,config,Paths.get(args.head,algorithm).toUri.toString)
        require(stats("train/rows")==4 && stats("valid/rows")==1 && stats("test/rows")==1)
        require(stats("train/selected_1")==0 && stats("train/selected_2")==1 && stats("train/selected_3")==1)
        require(stats("train/selected_0")== (if(algorithm=="variance")1 else 0))
        require(stats("train/retention")== (if(algorithm=="variance")0.75 else 0.5))
        println("VERIFIED "+algorithm+" "+stats("train/selected"))
      }
    } finally spark.stop()
  }
}
