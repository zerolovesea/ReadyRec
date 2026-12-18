package org.readyrec.batch

import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.util.Locale

import com.fasterxml.jackson.core.JsonParser
import com.fasterxml.jackson.databind.{DeserializationFeature,JsonNode,ObjectMapper}
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.spark.rdd.RDD
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.sql.functions._
import org.apache.spark.sql.types.{LongType,StringType}
import org.apache.spark.storage.StorageLevel

import scala.collection.JavaConverters._
import scala.collection.mutable
import HiveFeatureOps._
import StudioFeatures.FeatureRow

/** Version 2 reads immutable, pre-authorized Hive projections. It never
  * resolves a database, executes user-supplied SQL, or accepts arbitrary paths.
  * Each input and the result are materialized and checked before use. */
object HiveFeatures {
  private val json=new ObjectMapper().enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION)
    .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
  private val CellLimit=1800000
  private val indexName="__rr_id"
  private val folds=Set("train","valid","test")
  private val namePattern="[a-zA-Z_][a-zA-Z0-9_]{0,63}"
  private val shaPattern="[a-f0-9]{64}"
  private def lower(value:String):String=value.toLowerCase(Locale.ROOT)
  private def hex(md:MessageDigest):String=md.digest().map("%02x".format(_)).mkString

  private def manifest(fs:FileSystem,root:Path,expected:String):JsonNode={
    val path=new Path(root,"feature.json")
    val status=fs.getFileLinkStatus(path)
    require(status.isFile && !status.isSymlink && status.getLen>0 && status.getLen<=1024*1024,"invalid feature manifest")
    val bytes=new Array[Byte](status.getLen.toInt)
    val in=fs.open(path)
    try {in.readFully(bytes);require(in.read()== -1)} finally in.close()
    val md=MessageDigest.getInstance("SHA-256")
    md.update(bytes)
    require(expected.matches(shaPattern) && hex(md)==expected,"Hive feature binding mismatch")
    val m=json.readTree(bytes)
    require(m.path("format").asInt==2 && m.path("signature").asText.matches(shaPattern),"unsupported Hive manifest")
    m
  }

  private def put(md:MessageDigest,s:String):Unit={
    val b=s.getBytes(StandardCharsets.UTF_8)
    md.update((b.length>>>24).toByte)
    md.update((b.length>>>16).toByte)
    md.update((b.length>>>8).toByte)
    md.update(b.length.toByte)
    md.update(b)
  }

  // Mask the lowest 20 mantissa bits to tolerate small JVM / Go differences.
  // Only row IDs, verification digests and folds return to the driver.
  private def reference(row:FeatureRow):String={
    val md=MessageDigest.getInstance("SHA-256")
    def number(v:Double):Unit={
      require(java.lang.Double.isFinite(v))
      val bits=if(v==0)0L else java.lang.Double.doubleToLongBits(v) & ~0xfffffL
      put(md,"%016x".format(bits))
    }
    Seq(row.id,row.user,row.item,row.group,row.split,row.time.toString,row.known.toString).foreach(put(md,_))
    number(row.weight);number(row.label);row.x.foreach(number)
    hex(md)
  }

  private case class Projection(name:String,cols:Vector[String],kinds:Vector[String],rows:Int,digest:String,path:String)
  private def projections(m:JsonNode):Vector[Projection]={
    val raw=m.path("tables")
    require(raw.isArray && raw.size()>0 && raw.size()<=8,"invalid projection count")
    val all=raw.elements.asScala.zipWithIndex.map{case(n,i)=>
      def names(k:String):Vector[String]={
        require(n.path(k).isArray)
        n.get(k).elements.asScala.map(x=>{require(x.isTextual);x.asText}).toVector
      }
      val p=Projection(n.path("name").asText,names("columns"),names("kinds"),n.path("rows").asInt,
        n.path("digest").asText,n.path("path").asText)
      require(p.path.matches("readyrec-hive/s_[a-f0-9]{32}/"+i) && p.digest.matches(shaPattern),"invalid projection binding")
      require(p.name.matches(namePattern) && p.cols.nonEmpty && p.cols.size<=64 && p.rows>=1 && p.rows<=100000)
      require(p.cols.forall(c=>c.matches(namePattern) && lower(c)!=indexName) && p.cols.map(lower).distinct.size==p.cols.size)
      require(p.kinds.size==p.cols.size && p.kinds.forall(Set("text","number")))
      p
    }.toVector
    require(all.map(p=>lower(p.name)).distinct.size==all.size && all.map(p=>p.path.split("/")(1)).distinct.size==1)
    require(all.map(p=>p.cols.size*p.rows).sum<=CellLimit,"projection budget")
    all
  }

  private def source(spark:SparkSession,fs:FileSystem,p:Projection):DataFrame={
    val root=new Path(fs.getWorkingDirectory,p.path)
    for(dir<-Seq(root.getParent.getParent,root.getParent,root)){
      val info=fs.getFileLinkStatus(dir)
      require(info.isDirectory && !info.isSymlink,"projection directory unavailable")
    }
    val files=fs.listStatus(root)
    require(files.nonEmpty && files.length<=1024 && files.forall(f=>f.isFile && !f.isSymlink),"unsafe projection")
    val raw=spark.read.parquet(root.toString)
    val schema=raw.schema
    require(schema.fieldNames.toSet==p.cols.toSet+indexName && schema.size==p.cols.size+1 &&
      schema(indexName).dataType==LongType && p.cols.forall(c=>schema(c).dataType==StringType),"projection schema mismatch")
    val names=col(indexName) +: p.cols.zipWithIndex.map{case(c,i)=>coalesce(col(c),lit("")).as("v"+i)}
    val frame=raw.select(names:_*).persist(StorageLevel.MEMORY_AND_DISK)
    var valid=false
    try{
      // One bounded ordered partition hashes the projection without copying
      // raw records into driver memory. All joins and feature work stay parallel.
      val checks=frame.repartition(1).sortWithinPartitions(indexName).rdd.mapPartitions{it=>
        val h=MessageDigest.getInstance("SHA-256")
        var count=0L
        it.foreach{r=>
          count+=1
          require(count<=p.rows && !r.isNullAt(0) && r.getLong(0)==count,"non-contiguous row identity")
          var k=1
          while(k<r.length){put(h,r.getString(k));k+=1}
        }
        Iterator.single((count,hex(h)))
      }.collect()
      require(checks.length==1 && checks(0)._1==p.rows && checks(0)._2==p.digest,"projection digest mismatch")
      valid=true
      frame
    }finally if(!valid)frame.unpersist(false)
  }

  /** Reproduce data.assemble's multi-hop namespace. A nullable intermediate
    * join key stays nullable; it may not be recovered from the original fact.
    * Spark sees generated slot names only, even for collisions like dim.id. */
  private def assemble(m:JsonNode,tables:Vector[Projection],frames:Map[String,DataFrame]):(DataFrame,Vector[String])={
    val raw=m.path("joins")
    require(raw.isArray && raw.size()<tables.size)
    val joins=raw.elements.asScala.toVector
    val byName=tables.map(t=>t.name->t).toMap
    val base=byName(m.path("base").asText)
    var frame=frames(base.name)
    var names=base.cols
    val bound=mutable.Map(base.name->base.cols.zipWithIndex.toMap)
    joins.zipWithIndex.foreach{case(j,i)=>
      val left=j.path("left").asText
      val right=j.path("right").asText
      val key=j.path("key").asText
      val foreign=j.path("foreign").asText
      val kind=j.path("kind").asText
      require(bound.get(left).exists(_.contains(key)) && !bound.contains(right) && byName.contains(right),"disconnected or cyclic join")
      require(kind=="left" || kind=="inner","unsupported join type")
      val slot=bound(left)(key)
      require(names(slot)!=m.path("label").asText("") && names(slot)!=m.path("label_ready").asText(""),"outcome join")
      val dim=byName(right)
      val fk=dim.cols.indexOf(foreign)
      require(fk>=0 && dim.kinds(fk)==byName(left).kinds(byName(left).cols.indexOf(key)),"incompatible join keys")
      val retain=joins.drop(i+1).exists(e=>e.path("left").asText==right && e.path("key").asText==foreign)
      val keep=dim.cols.indices.filter(k=>k!=fk || retain).toVector
      val previous=names.size
      bound(right)=keep.zipWithIndex.map{case(k,v)=>
        val name=dim.cols(k)
        val output=if(names.contains(name)) right+"."+name else name
        require(!names.contains(output),"ambiguous join output")
        names=names :+ output
        name->(previous+v)
      }.toMap
      require(names.size<=128 && (names.size*base.rows<=CellLimit || names.size*frame.count()<=CellLimit),"join budget")
      val rhs=frames(right).select(dim.cols.indices.map(k=>col("v"+k).as("r"+k)):_*).where(col("r"+fk)=!="")
      require(rhs.groupBy("r"+fk).count().where(col("count")>1).limit(1).count()==0,"duplicate dimension key")
      val joined=frame.join(rhs,col("v"+slot)===col("r"+fk),kind)
      val columns=Vector(col(indexName)) ++ (0 until previous).map(k=>col("v"+k)) ++
        keep.zipWithIndex.map{case(k,v)=>coalesce(col("r"+k),lit("")).as("v"+(previous+v))}
      frame=joined.select(columns:_*)
    }
    (frame,names)
  }

  private def cutoffs(events:RDD[Event],p:Program):(Long,Long)={
    val size=events.count()
    require(size>=3 && size<=100000 && size*p.width<=CellLimit,"invalid event count")
    // Find the nominal last time per fold; all ties stay in that fold.
    val first=if(size<10)size-2 else math.max(1L,size*p.train/100)
    val second=if(size<10)size-1 else math.max(2L,size*(p.train+p.valid)/100)
    val times=events.map(_.time).sortBy(identity).zipWithIndex()
      .filter{case(_,i)=>i==first-1 || i==second-1}.collect().sortBy(_._2)
    require(times.length==2,"empty fold")
    val ta=times.head._1
    val tb=times.last._1
    val cuts=events.mapPartitions{it=>
      var a=Long.MaxValue;var b=Long.MaxValue
      it.foreach{r=>if(r.time>ta)a=math.min(a,r.time);if(r.time>tb)b=math.min(b,r.time)}
      Iterator.single(a->b)
    }.treeReduce{case((a,b),(x,y))=>(math.min(a,x),math.min(b,y))}
    require(cuts._1<cuts._2 && cuts._2<p.until,"empty chronological fold")
    cuts
  }

  private def verify(frame:DataFrame,m:JsonNode):Unit={
    val counts=frame.groupBy("split").count().collect().map(r=>r.getString(0)->r.getLong(1)).toMap
    require(counts.keySet==folds && counts.forall{case(k,n)=>m.path("counts").path(k).asLong==n},"Hive fold count mismatch")
    val refs=m.path("references")
    require(refs.isArray && refs.size()>=3 && refs.size()<=15)
    val want=refs.elements.asScala.map(r=>r.path("id").asText->r.path("digest").asText).toMap
    require(want.size==refs.size() && want.forall{case(id,h)=>id.matches("[1-9][0-9]{0,5}") && h.matches(shaPattern)})
    val spark=frame.sparkSession
    import spark.implicits._
    val rows=frame.as[FeatureRow].rdd.filter(r=>want.contains(r.id)).map(r=>(r.id,r.split,reference(r))).collect()
    require(rows.length==want.size && rows.map(_._2).toSet==folds && rows.forall(r=>want(r._1)==r._3),"Hive feature reference mismatch")
  }

  def run(spark:SparkSession,root:String,copies:Int):DataFrame={
    require(copies==1,"Hive projections cannot be replicated")
    val path=new Path(root)
    val local=spark.sparkContext.master.startsWith("local[")
    require(path.isAbsolute && (path.toUri.getScheme=="hdfs" || (local && path.toUri.getScheme=="file")))
    val fs=path.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val m=manifest(fs,path,spark.conf.get("spark.readyrec.studio.featureDigest"))
    val tables=projections(m)
    val inputs=mutable.Map.empty[String,DataFrame]
    try{
      tables.foreach(t=>inputs(t.name)=source(spark,fs,t))
      val (joined,names)=assemble(m,tables,inputs.toMap)
      val p=program(m,names)
      // Renumber *after* inner joins and *before* the event-time watermark.
      val events=joined.orderBy(indexName).rdd.zipWithIndex().flatMap{case(row,i)=>
        event(p,Array.tabulate(names.size)(k=>row.getString(k+1)),i+1)
      }.persist(StorageLevel.MEMORY_AND_DISK_SER)
      try{
        val (a,b)=cutoffs(events,p)
        val parts=math.max(4,math.min(64,spark.sparkContext.defaultParallelism*2))
        val computed=events.groupBy(_.user,parts).flatMap{case(_,history)=>
          HiveFeatureOps.transform(history.toArray.sortBy(r=>(r.time,r.id)),p,a,b)
        }
        import spark.implicits._
        val output=computed.toDF().persist(StorageLevel.MEMORY_AND_DISK)
        var complete=false
        try{
          verify(output,m)
          complete=true
          output
        }finally if(!complete)output.unpersist(false)
      }finally events.unpersist(false)
    }finally inputs.values.foreach(_.unpersist(false))
  }
}
