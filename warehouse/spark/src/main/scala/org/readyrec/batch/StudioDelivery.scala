package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import com.fasterxml.jackson.databind.node.ObjectNode
import java.time.LocalDate
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.sql.functions._
import scala.collection.JavaConverters._

/** A new external table is owned by exactly one public graph. Retrying the
  * same intent may adopt its verified partition but can never replace it. */
private[batch] object StudioDelivery {
  def execute(spark:SparkSession,root:Path,attempt:Path,req:JsonNode,data:DataFrame,stats:ObjectNode):(String,DataFrame)={
    def quoted(n:String)="`"+n+"`"
    val target=req.get("target")
    val dest=req.get("destination")
    val job=req.get("id").asText
    val train=req.get("train_id").asText
    val predict=req.get("predict_id").asText
    val generation=req.get("generation").asLong
    val id=req.get("delivery_id").asText
    val sink=target.get("sink").asText
    val db=target.get("database").asText
    val table=target.get("table").asText
    val prefix=req.get("prefix").asText
    val write=req.get("phase").asText=="deliver"
    require(Set("user","detail")(sink) && sink==dest.get("sink").asText && generation==1)
    require(id.matches("delivery_[0-9a-f]{64}") && Seq(train,predict).forall(_.matches("a_[a-f0-9]{32}")))
    require(db==req.get("database").asText && db.matches("[a-z][a-z0-9_]{0,63}") && prefix.matches("[a-z][a-z0-9_]{0,25}"))
    require(table==prefix+"_"+sink+"_"+job.substring(2,26))
    val names=(if(sink=="user")Vector("user_id","course_id","ranking") else Vector("seed_id","item_id","pos"))++
      Vector("score","reason","model_id","build_id","generation")
    val keys=Vector(if(sink=="user")"biz_date" else "dt","scene","delivery_id")
    require(names==target.get("columns").elements.asScala.map(_.asText).toVector)
    require(keys==target.get("partitions").elements.asScala.map(_.asText).toVector)
    val types=Vector("string","string","int","double","string","string","string","bigint")
    val scene=dest.get("scene").asText
    val day=LocalDate.parse(dest.get("date").asText).toString
    require(day.matches("[0-9]{4}-[0-9]{2}-[0-9]{2}") && scene.matches("[a-z][a-z0-9_]{0,31}"))
    val date=dest.get("format").asText match{
      case "yyyyMMdd"=>day.replace("-","")
      case "yyyy-MM-dd"=>day
    }
    val mapping=keys.zip(Vector(date,scene,id))
    val where=mapping.map{case(k,v)=>quoted(k)+"='"+v+"'"}
    val part=where.mkString("PARTITION (",", ",")")
    val full=quoted(db)+"."+quoted(table)
    val loc=new Path(root,"hive/"+table)
    val output=new Path(root,"delivery/"+id)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    require(Seq(loc,output).forall(_.toString.matches("hdfs://[a-zA-Z0-9.:_/-]+")))
    require(spark.conf.get("spark.sql.catalogImplementation")=="hive")
    val hive=new org.apache.hadoop.hive.conf.HiveConf()
    require(Option(hive.get("hive.metastore.uris")).exists(_.trim.nonEmpty))
    val expected=data.select(col("subject"),col("item"),col("rank"),col("score"),col("reason"),
      lit(train),lit(predict),lit(generation)).toDF(names:_*)
    val sizes=expected.agg(count(lit(1)),countDistinct(col(names.head))).head()
    val countRows=sizes.getLong(0)
    require(countRows>0 && sizes.getLong(1)>0)
    def compare(actual:DataFrame):Unit={
      require(actual.schema.fields.map(_.dataType.typeName.replace("integer","int").replace("long","bigint")).toVector==types)
      require(actual.columns.toVector==names && actual.count()==countRows && expected.except(actual).isEmpty,"partition content drift")
    }
    if(!spark.catalog.tableExists(db,table)){
      require(write && !fs.exists(loc))
      val ddl=names.zip(types).map{case(n,t)=>quoted(n)+" "+t}.mkString(", ")
      val partitions=keys.map(n=>quoted(n)+" string").mkString(", ")
      spark.sql(s"CREATE EXTERNAL TABLE $full ($ddl) PARTITIONED BY ($partitions) STORED AS PARQUET LOCATION '$loc' TBLPROPERTIES ('readyrec.run'='$job','readyrec.delivery'='$id')")
    }
    def describe(suffix:String)=spark.sql("DESCRIBE FORMATTED "+full+" "+suffix).take(257)
      .map(r=>Option(r.getString(0)).getOrElse("").trim->Option(r.getString(1)).getOrElse("").trim).toVector
    val meta=describe("")
    require(meta.size<=256 && meta.take(11)==(names++keys).zip(types++Vector.fill(3)("string")))
    require(meta.contains("Type"->"EXTERNAL") && meta.contains("Provider"->"hive") &&
      meta.exists{case(k,v)=>k=="Location" && new Path(v)==loc} &&
      meta.contains("InputFormat"->"org.apache.hadoop.hive.ql.io.parquet.MapredParquetInputFormat") &&
      meta.exists{case(k,v)=>k=="Table Properties" && v.contains("readyrec.run="+job) && v.contains("readyrec.delivery="+id)})
    def partitions=spark.sql("SHOW PARTITIONS "+full).take(2).map(_.getString(0)).toVector
    val required=mapping.map{case(k,v)=>k+"="+v}.mkString("/")
    if(write && partitions.isEmpty){
      if(!fs.exists(output)){
        val stage=new Path(attempt,"staged")
        expected.write.parquet(stage.toString)
        compare(spark.read.parquet(stage.toString))
        require(fs.mkdirs(output.getParent) && !fs.exists(output) && fs.rename(stage,output))
      }
      compare(spark.read.parquet(output.toString))
      spark.sql(s"ALTER TABLE $full ADD $part LOCATION '$output'")
    }
    require(partitions==Vector(required) && describe(part).exists{case(k,v)=>k=="Location" && new Path(v)==output})
    val query="SELECT "+names.map(quoted).mkString(", ")+" FROM "+full+" WHERE "+where.mkString(" AND ")
    compare(spark.sql(query))
    val sql=query+" ORDER BY "+quoted(names.head)+", "+quoted(names(2))+" LIMIT 10"
    stats.put("result_rows",countRows).put("subjects",sizes.getLong(1))
    (sql,spark.sql(sql))
  }
}
