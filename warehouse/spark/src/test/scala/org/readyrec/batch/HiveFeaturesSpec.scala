package org.readyrec.batch

import java.nio.file.{Files,Paths}
import java.security.MessageDigest
import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.databind.node.ObjectNode
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.spark.sql.{Row,SparkSession}
import org.apache.spark.sql.types.{LongType,StringType,StructField,StructType}
import scala.collection.JavaConverters._
import scala.util.Try
import StudioFeatures.FeatureRow

/** Local-only comparison with the Go-generated synthetic Hive fixture.
  * No site Hive client, private row, or external service is accessed. */
object HiveFeaturesSpec {
  def main(args:Array[String]):Unit={
    val in=Paths.get(args(0))
    val work=Paths.get(args(1))
    require(in.isAbsolute && work.isAbsolute && args.length==3)
    val json=new ObjectMapper()
    val spark=SparkSession.builder().getOrCreate()
    val sc=spark.sparkContext
    sc.setLogLevel("ERROR")
    require(sc.master.startsWith("local[") && sc.hadoopConfiguration.get("fs.defaultFS")=="file:///")
    val fs=FileSystem.getLocal(sc.hadoopConfiguration)
    val old=fs.getWorkingDirectory
    fs.setWorkingDirectory(new Path(work.toUri))
    val meta=json.readTree(Files.readAllBytes(in.resolve("feature.json")))
    val tables=json.readTree(Files.readAllBytes(in.resolve("tables.json")))
    val expected=json.readTree(Files.readAllBytes(in.resolve("samples.json")))
    def root=in.toUri.toString
    val digest="spark.readyrec.studio.featureDigest"
    try {
      import spark.implicits._
      tables.elements.asScala.zipWithIndex.foreach{case(t,i)=>
        val name=meta.path("tables").get(i).path("path").asText
        require(name.matches("readyrec-hive/s_[0-9a-f]{32}/"+i))
        val cols=t.path("columns").elements.asScala.map(_.asText).toVector
        val schema=StructType(cols.map(c=>StructField(c,StringType)) :+ StructField("__rr_id",LongType))
        val values=t.path("rows").elements.asScala.zipWithIndex.map{case(row,n)=>
          Row.fromSeq(row.elements.asScala.map(_.asText).toVector :+ (n.toLong+1))
        }.toVector.reverse
        spark.createDataFrame(sc.parallelize(values,2),schema).write.parquet(work.resolve(name).toUri.toString)
      }
      spark.conf.set(digest,args(2))
      val output=HiveFeatures.run(spark,root,1)
      val actual=try output.as[FeatureRow].collect().map(r=>r.id->r).toMap finally output.unpersist(true)
      require(actual.size==expected.size())
      expected.elements.asScala.foreach{e=>
        val row=actual(e.get("id").asText)
        require(row.user==e.get("user").asText && row.item==e.get("item").asText && row.group==e.get("group").asText)
        require(row.split==e.get("split").asText && row.time==e.get("time").asLong && row.known==e.get("known").asLong)
        require(row.label==e.get("label").asDouble && row.weight==e.get("weight").asDouble)
        require(row.x.size==e.get("x").size())
        row.x.indices.foreach{i=>
          val value=e.get("x").get(i).asDouble
          require(math.abs(row.x(i)-value)<=1e-10*math.max(1.0,math.abs(value)),"numeric feature mismatch")
        }
      }
      require(Try(HiveFeatures.run(spark,root,10)).isFailure)
      spark.conf.set(digest,"0"*64)
      require(Try(HiveFeatures.run(spark,root,1)).isFailure)
      def tamper(k:String)(edit:ObjectNode=>Unit):Unit={
        val m=meta.deepCopy[ObjectNode]()
        edit(m)
        val dir=Files.createDirectory(work.resolve(k))
        val bytes=json.writeValueAsBytes(m)
        Files.write(dir.resolve("feature.json"),bytes)
        spark.conf.set(digest,MessageDigest.getInstance("SHA-256").digest(bytes).map("%02x".format(_)).mkString)
        require(Try(HiveFeatures.run(spark,dir.toUri.toString,1)).isFailure,"tampered fixture was accepted")
      }
      tamper("path")(m=>m.get("tables").get(0).asInstanceOf[ObjectNode].put("path","../escape"))
      tamper("content")(m=>m.get("tables").get(0).asInstanceOf[ObjectNode].put("digest","0"*64))
      tamper("row")(m=>m.get("references").get(0).asInstanceOf[ObjectNode].put("digest","0"*64))
      tamper("leak")(m=>m.get("nodes").get(0).asInstanceOf[ObjectNode].put("op","number").put("x",m.get("label").asText))
      println("VERIFIED Hive features, rows="+actual.size+" columns="+actual.head._2.x.size+" and rejection checks")
    } finally {
      fs.setWorkingDirectory(old)
      spark.stop()
    }
  }
}
