package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import com.fasterxml.jackson.databind.node.ObjectNode
import java.nio.file.{Files,Paths}
import java.security.{DigestOutputStream,MessageDigest}
import java.util.zip.{GZIPInputStream,GZIPOutputStream}
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.sql.functions._
import scala.collection.JavaConverters._
import scala.collection.mutable

/** The client keeps the reversible dictionaries. Only bounded numeric inputs,
  * surrogate keys and time cutoffs cross the separate GPU trust boundary.
  */
private final class StudioTorch(spark:SparkSession,fs:FileSystem,req:JsonNode,dir:java.nio.file.Path,
                                save:(String,Array[Byte])=>Unit) {
  import StudioGraph.json
  import spark.implicits._
  private val config=req.get("config")
  private val gpu=config.get("gpu")
  private val params=config.get("params")
  private val count=config.path("effective_rows").asInt
  private val rec=params.path("top_k").asInt>0
  private val algorithm=config.path("algorithm").asText
  require(count>0 && count<=req.path("rows").asInt && count<=100000 && gpu!=null)
  private def digest(md:MessageDigest)=md.digest.map("%02x".format(_)).mkString
  private def waitGPU(exchange:String,weights:String,candidates:Option[String]=None):JsonNode={
    require(exchange.matches("[0-9a-f]{64}") && (weights=="-" || weights.matches("[0-9a-f]{64}")))
    save("step","gpu".getBytes("UTF-8"))
    save("bridge",(exchange+" "+weights+candidates.map(" "+_).getOrElse("")).getBytes("UTF-8"))
    val dst=dir.resolve("torch-done.json")
    val until=System.nanoTime()+3600L*1000000000L
    while(!Files.exists(dst)){
      require(!Files.exists(dir.resolve("torch-failed")) && System.nanoTime()<until,"GPU exchange failed")
      Thread.sleep(500)
    }
    require(Files.size(dst)<=1024*1024)
    val out=json.readTree(Files.readAllBytes(dst))
    require(out.path("exchange").asText==exchange && out.path("weights").asText.matches("[0-9a-f]{64}") &&
      (weights=="-" || weights==out.path("weights").asText) &&
      out.path("attempt")==req.path("attempt") && out.path("device")==gpu.path("device") &&
      out.path("torch_version")==gpu.path("version") && out.path("code")==gpu.path("code_digest"))
    require(out.path("candidates").asText("")==candidates.getOrElse(""),"GPU candidate digest mismatch")
    out
  }

  private def withSecondary(frame:DataFrame,source:Path):DataFrame={
    val secondary=gpu.path("secondary_digest").asText("")
    if(secondary.isEmpty)return frame
    val aux=new Path(source.getParent,"other")
    require(fs.mkdirs(aux))
    fs.copyFromLocalFile(false,false,new Path(dir.resolve("secondary.json").toUri),new Path(aux,"feature.json"))
    if(!req.path("hive").asBoolean(false)){
      Seq("ratings.jsonl","users.jsonl","movies.jsonl").foreach(n=>
        fs.copyFromLocalFile(false,false,new Path(dir.resolve(n).toUri),new Path(aux,n)))
    }
    spark.conf.set("spark.readyrec.studio.featureDigest",secondary)
    val other=if(req.path("hive").asBoolean(false))HiveFeatures.run(spark,aux.toString,1) else StudioFeatures.run(spark,aux.toString,1)
    val keys=Seq("id","user","item","time","known","split")
    frame.join(other.select((keys.map(col):+col("label").as("secondary")):_*),keys,"inner")
  }
  def train(frame:DataFrame,source:Path,model:Path,result:ObjectNode):Map[String,Double]={
    val data=withSecondary(frame,source)
    val multi=data.columns.contains("secondary")
    val folds=mutable.Map.empty[String,Double].withDefaultValue(0.0)
    val dict=Seq("id","user","item","group").map(n=>n->mutable.LinkedHashMap.empty[String,String]).toMap
    val hash=MessageDigest.getInstance("SHA-256")
    val zipped=new GZIPOutputStream(new DigestOutputStream(Files.newOutputStream(dir.resolve("features.jsonl.gz")),hash),131072)
    try data.orderBy("id").toLocalIterator().asScala.foreach{ r=>
      val obj=json.createObjectNode()
      dict.foreach{case(k,table)=>
        val key=r.getAs[String](k)
        obj.put(k,if(key.isEmpty)"" else table.getOrElseUpdate(key,(table.size+1).toString))
      }
      val fold=r.getAs[String]("split")
      folds(fold+"/rows")+=1.0
      obj.put("split",fold).put("time",r.getAs[Long]("time")).put("known",r.getAs[Long]("known"))
        .put("weight",r.getAs[Double]("weight")).put("label",r.getAs[Double]("label"))
      if(multi)obj.put("secondary",r.getAs[Double]("secondary"))
      val x=obj.putArray("x")
      r.getAs[Seq[Double]]("x").foreach(v=>x.add(v))
      zipped.write(json.writeValueAsBytes(obj));zipped.write(10)
    } finally zipped.close()
    require(dict("id").size==count && folds.values.sum==count)
    val out=waitGPU(digest(hash),"-")
    val meta=json.createObjectNode()
    Seq("weights","exchange","code").foreach(n=>meta.put(n,out.path(n).asText))
    val keys=meta.putObject("keys")
    dict.filterKeys(k=>if(rec)k=="user" || k=="item" else k=="id").foreach{case(k,table)=>
      val values=keys.putArray(k);values.add("")
      table.keys.foreach(v=>values.add(v))
    }
    require(fs.mkdirs(model))
    val f=fs.create(new Path(model,"torch.json"),false)
    try f.write(json.writeValueAsBytes(meta)) finally f.close()
    result.set[JsonNode]("torch",out.get("progress"))
    val measured=out.get("metrics").fields.asScala.map{entry=>
      val k=entry.getKey;val v=entry.getValue
      require(v.isNumber && java.lang.Double.isFinite(v.asDouble) && k.length<=120)
      k->v.asDouble
    }.toMap
    measured++folds
  }

  /** Remap each parent pool using this particular model's frozen dictionary.
    * Never send a raw subject, item, source reason or path to the GPU. */
  private def exportPools(keys:JsonNode,pools:StudioCascade.Pools):String={
    def reverse(name:String):Map[String,String]={
      val a=keys.path(name)
      require(a.isArray && a.size>1 && a.get(0).asText=="")
      val d=(1 until a.size).map(i=>a.get(i).asText->i.toString).toMap
      require(d.size==a.size-1 && !d.contains(""))
      d
    }
    val users=reverse("user")
    val items=reverse("item")
    val seen=mutable.HashSet.empty[String]
    val hash=MessageDigest.getInstance("SHA-256")
    val file=dir.resolve("candidates.jsonl.gz")
    val zip=new GZIPOutputStream(new DigestOutputStream(Files.newOutputStream(file),hash),131072)
    try pools.toLocalIterator.foreach{case(user,pool)=>
      require(seen.add(user) && pool.items.size<=params.path("pool").asInt)
      val row=json.createObjectNode().put("subject",users(user))
      val values=row.putArray("items")
      pool.items.foreach(x=>values.add(items(x.item)))
      zip.write(json.writeValueAsBytes(row))
      zip.write(10)
    }finally zip.close()
    require(seen.size==users.size && Files.size(file)<=64*1024*1024)
    digest(hash)
  }

  def predict(model:Path,pools:Option[StudioCascade.Pools]=None):DataFrame={
    val file=fs.open(new Path(model,"torch.json"))
    val meta=try json.readTree(file:java.io.InputStream) finally file.close()
    require(meta.path("code")==gpu.path("code_digest"))
    val cascade=req.hasNonNull("cascade")
    val keys=meta.get("keys")
    val candidates=pools.map(p=>exportPools(keys,p))
    val out=waitGPU(meta.get("exchange").asText,meta.get("weights").asText,candidates)
    val path=dir.resolve("predictions.jsonl.gz")
    require(Files.size(path)<=64*1024*1024)
    val md=MessageDigest.getInstance("SHA-256")
    val stream=new java.security.DigestInputStream(Files.newInputStream(path),md)
    val reader=scala.io.Source.fromInputStream(new GZIPInputStream(stream),"UTF-8")
    def lookup(k:String,key:String):String={
      require(key.matches("[1-9][0-9]{0,5}"))
      val v=keys.path(k).path(key.toInt)
      require(v.isTextual && v.asText.nonEmpty)
      v.asText
    }
    val k=if(cascade)params.path("pool").asInt else math.max(1,params.path("top_k").asInt)
    // A fully rejected pool has one additional rank-zero marker.
    val limit=math.min(count,keys.path(if(rec)"user" else "id").size-1)*(k+pools.size)
    val reasonCode=algorithm.toUpperCase(java.util.Locale.ROOT)
    val data=try reader.getLines().zipWithIndex.map{case(line,i)=>
      require(i<limit && line.length<=1024)
      val r=json.readTree(line)
      val rank=r.path("rank").asInt
      val score=r.path("score").asDouble
      val reason=r.path("reason").asText
      require(r.path("rank").isInt && r.path("score").isNumber && java.lang.Double.isFinite(score))
      val subject=lookup(if(rec)"user" else "id",r.path("subject").asText)
      val item=if(pools.isDefined && rank== -1){
        require(reason=="INELIGIBLE" && score==0.0)
        lookup("item",r.path("item").asText)
      } else if(rec && rank>0){
        require(rank<=k && reason==reasonCode)
        lookup("item",r.path("item").asText)
      } else {
        require(r.path("item").asText==""
          && (if(rec)rank==0 && reason=="NO_CANDIDATE" else rank==1 && reason=="PREDICTION"))
        ""
      }
      (subject,item,rank,score,if(rec && rank>0)reasonCode else reason)
    }.toVector finally reader.close()
    require(digest(md)==out.path("output").asText && data.size==out.path("metrics").path("predictions").asInt)
    spark.sparkContext.parallelize(data,12).toDF("subject","item","rank","score","reason")
  }
}
