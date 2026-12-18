package org.readyrec.batch

import java.io.{ByteArrayInputStream,ByteArrayOutputStream,DataInputStream,DataOutputStream}
import java.nio.charset.StandardCharsets
import java.security.MessageDigest

import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import org.apache.hadoop.fs.Path
import org.apache.spark.rdd.RDD
import org.apache.spark.sql.{DataFrame,Row,SparkSession}
import org.apache.spark.sql.functions.col
import org.apache.spark.storage.StorageLevel
import scala.collection.mutable

import StudioRankMath._
import StudioRank._

/** Trusted Studio entry points. The launcher supplies the root and a frozen
  * feature frame. Only bounded model parameters cross the driver boundary. */
object StudioModels {
  private def event(r:Row,o:Options):Event={
    val id=r.getString(0)
    val user=Option(r.getString(1)).getOrElse("")
    val item=Option(r.getString(2)).getOrElse("")
    val group=Option(r.getString(3)).getOrElse("")
    val fold=r.getString(4) match{
      case "train"=>0
      case "valid"=>1
      case "test"=>2
      case _=>throw new IllegalArgumentException("invalid split")
    }
    require(!r.anyNull || (0 until r.size).forall(i=> !r.isNullAt(i) || i>=1 && i<=3),"null feature")
    val time=r.getLong(5)
    val known=r.getLong(6)
    val label=r.getDouble(7)
    val weight=r.getDouble(8)
    val xs=r.getSeq[java.lang.Double](9)
    require(xs.length<=32 && (!o.trainable || xs.nonEmpty) && xs.forall(x=>x!=null && finite(x)),"invalid feature vector")
    require(id!=null && id.nonEmpty && id.length<=256 && known>=time && finite(label) && finite(weight) && weight>=0 &&
      (!o.binary || label==0 || label==1),"invalid sample")
    if(o.rec)require(user.nonEmpty && user.length<=256 && item.nonEmpty && item.length<=256 && group.length<=256 &&
      (o.trainable || weight==0 || weight==1),"invalid recommendation sample")
    Event(id,user,item,group,time,known,fold,label,weight,xs.map(_.doubleValue).toArray)
  }
  private[batch] def inputs(features:DataFrame,o:Options):RDD[Array[Event]]={
    val raw=features.select("id","user","item","group","split","time","known","label","weight","x")
    if(!o.rec) raw.rdd.map(r=>Array(event(r,o)))
    else raw.repartition(col("user")).sortWithinPartitions("user","time","id").rdd.mapPartitions{it=>
      val stream=it.buffered
      new Iterator[Array[Event]]{
        def hasNext:Boolean=stream.hasNext
        def next():Array[Event]={
          val user=stream.head.getString(1)
          val seen=mutable.HashSet.empty[String]
          val group=mutable.ArrayBuffer.empty[Event]
          while(stream.hasNext && stream.head.getString(1)==user){
            val sample=event(stream.next(),o)
            require(group.length<10000 && seen.add(sample.item),"duplicate user-item or oversized history")
            group+=sample
          }
          group.toArray
        }
      }
    }
  }

  private final class Stats extends Serializable{
    var width=0
    var present=false
    var subjects=0L
    val rows=new Array[Long](3)
    val earliest=Array.fill[Long](3)(Long.MaxValue)
    val latest=Array.fill[Long](3)(Long.MinValue)
    val available=Array.fill[Long](3)(Long.MinValue)
    val items=mutable.Map.empty[String,String]
    def dimension(n:Int):Unit={
      require(!present || width==n,"feature dimension drift")
      width=n;present=true
    }
    def register(item:String,g:String):Unit={
      require(items.getOrElseUpdate(item,g)==g && items.size<=4096,"unstable group or catalog limit")
    }
    def add(group:Array[Event],rec:Boolean):Stats={
      if(rec)subjects+=1
      group.foreach{r=>
        dimension(r.x.length)
        val k=r.fold
        rows(k)+=1
        earliest(k)=math.min(earliest(k),r.time)
        latest(k)=math.max(latest(k),r.time)
        available(k)=math.max(available(k),r.known)
        if(rec)register(r.item,r.group)
      }
      require(subjects<=20000 && rows.sum<=2000000L,"input exceeds Spark budget")
      this
    }
    def merge(b:Stats):Stats={
      if(b.present)dimension(b.width)
      subjects+=b.subjects
      b.items.foreach{case(i,g)=>register(i,g)}
      var i=0
      while(i<3){
        rows(i)+=b.rows(i)
        earliest(i)=math.min(earliest(i),b.earliest(i))
        latest(i)=math.max(latest(i),b.latest(i))
        available(i)=math.max(available(i),b.available(i))
        i+=1
      }
      this
    }
    def validate():Unit={
      require(present && rows(0)>0 && rows.sum<=2000000L && subjects<=20000,"invalid dataset size")
      for(i<-0 until 2;j<-i+1 until 3 if rows(i)>0 && rows(j)>0)
        require(latest(i)<earliest(j) && available(i)<=earliest(j),"fold leakage")
    }
  }

  def train(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):Map[String,Double]={
    if(StudioIsolation.supports(config))return StudioIsolation.train(spark,features,config,modelRoot)
    if(StudioTrees.supports(config))return StudioTrees.train(spark,features,config,modelRoot)
    val o=options(config)
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    require(!fs.exists(root),"model root already exists")
    val groups=inputs(features,o).persist(StorageLevel.MEMORY_AND_DISK_SER)
    try{
      val stats=groups.treeAggregate(new Stats)((s,g)=>s.add(g,o.rec),(a,b)=>a.merge(b))
      stats.validate()
      val width=stats.width
      val metrics=mutable.Map("train/rows"->stats.rows(0).toDouble,"valid/rows"->stats.rows(1).toDouble,
        "test/rows"->stats.rows(2).toDouble,"train/input_width"->width.toDouble)
      val fitted=if(o.rec){
        val (cat,history)=index(groups,width,stats.earliest(0),stats.latest(0),o)
        metrics("index/items")=cat.items.length.toDouble
        metrics("index/subjects")=stats.subjects.toDouble
        val ranker=if(o.trainable){
          val (lr,training)=fit(rankingRows(groups,history,width),5+3*width,o)
          metrics++=training
          Some(lr)
        }else None
        Saved(width,cat,ranker)
      }else{
        val rows=groups.map(_.head)
        val (lr,training)=fit(rows.filter(r=>r.fold==0 && r.w>0).map(r=>Point(r.id,r.x,r.y,r.w)),width,o)
        metrics++=training
        Saved(width,Catalog(Array.empty,Array.empty),Some(lr))
      }
      // Evaluate only after the fitted state has been serialized and re-read.
      val bytes=encode(fitted)
      require(bytes.length<=16*1024*1024 && fs.mkdirs(root),"model storage budget")
      val output=fs.create(new Path(root,"model.bin"),false)
      try output.write(bytes) finally output.close()
      val bound=signature(config,o)
      val digest=sha(bytes)
      val saved=readBinary(spark,root,digest,o)
      require(java.util.Arrays.equals(bytes,encode(saved)),"model reload mismatch")
      if(o.rec)metrics++=evaluateRanking(groups,saved,o)
      else {
        val lr=saved.linear.get
        for((key,k)<-Seq("valid"->1,"test"->2) if stats.rows(k)>0){
          val measured=evaluate(groups.map(_.head).filter(r=>r.fold==k && r.w>0),lr,o)
          measured.foreach{case(name,v)=>metrics(key+"/"+name)=v}
        }
      }
      require(metrics.values.forall(finite),"non-finite measurements")
      val json=new ObjectMapper()
      val manifest=json.createObjectNode()
      manifest.put("format",1)
      manifest.put("algorithm",o.algorithm)
      manifest.put("config_digest",bound)
      manifest.put("model_digest",digest)
      manifest.put("width",width)
      val out=fs.create(new Path(root,"manifest.json"),false)
      try out.write(json.writeValueAsBytes(manifest)) finally out.close()
      metrics.toMap
    }finally groups.unpersist(false)
  }

  private[batch] def reload(spark:SparkSession,config:JsonNode,modelRoot:String,o:Options):Saved={
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val path=new Path(root,"manifest.json")
    require(fs.getFileStatus(path).getLen<=4096,"invalid manifest length")
    val in=fs.open(path)
    val meta=try new ObjectMapper().readTree(in) finally in.close()
    require(meta.path("format").asInt==1 && meta.path("config_digest").asText==signature(config,o) &&
      meta.path("algorithm").asText==o.algorithm,"model configuration mismatch")
    val state=readBinary(spark,root,meta.path("model_digest").asText,o)
    require(state.width==meta.path("width").asInt,"feature width changed")
    state
  }

  def predict(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):DataFrame={
    import spark.implicits._
    if(StudioIsolation.supports(config))return StudioIsolation.predict(spark,features,config,modelRoot)
    if(StudioTrees.supports(config))return StudioTrees.predict(spark,features,config,modelRoot)
    val o=options(config)
    val bound=spark.sparkContext.broadcast(reload(spark,config,modelRoot,o))
    val output=inputs(features,o).flatMap{rows=>
      val model=bound.value
      require(rows.forall(_.x.length==model.width),"feature width changed")
      if(o.rec) StudioRank.predict(rows,model,o)
      else rows.iterator.map(r=>Result(r.id,"",if(o.binary)"PROBABILITY" else "REGRESSION",1,model.linear.get.score(r.x)))
    }
    output.toDF()
  }

  private def sha(raw:Array[Byte]):String=MessageDigest.getInstance("SHA-256").digest(raw).map("%02x".format(_)).mkString
  private def signature(config:JsonNode,o:Options):String={
    val value=Seq("studio-model-v1",config.path("feature_version").asText(""),config.path("name").asText(""),
      config.path("version_name").asText(""),o.toString).mkString("\u0000")
    sha(value.getBytes(StandardCharsets.UTF_8))
  }

  // Explicit, length-bounded numeric format. No Java object deserialization.
  private def encode(m:Saved):Array[Byte]={
    val bytes=new ByteArrayOutputStream()
    val out=new DataOutputStream(bytes)
    out.writeInt(1)
    out.writeInt(m.width)
    out.writeInt(m.catalog.items.length)
    m.catalog.items.indices.foreach{i=>
      val a=m.catalog.items(i)
      out.writeUTF(a.item);out.writeUTF(a.group);out.writeInt(a.total);out.writeInt(a.pos)
      a.x.foreach(out.writeDouble)
      val edges=m.catalog.neighbors(i)
      out.writeInt(edges.length)
      edges.foreach{e=>out.writeInt(e.to);out.writeDouble(e.similarity)}
    }
    m.linear.foreach{l=>
      l.mean.foreach(out.writeDouble);l.scale.foreach(out.writeDouble);l.beta.foreach(out.writeDouble)
    }
    out.close()
    bytes.toByteArray
  }

  private def readBinary(spark:SparkSession,root:Path,digest:String,o:Options):Saved={
    val path=new Path(root,"model.bin")
    val fs=path.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val size=fs.getFileStatus(path).getLen
    require(size>0 && size<=16*1024*1024,"invalid model size")
    val bytes=new Array[Byte](size.toInt)
    val input=fs.open(path)
    try input.readFully(bytes) finally input.close()
    require(sha(bytes)==digest,"model digest mismatch")
    val in=new DataInputStream(new ByteArrayInputStream(bytes))
    def vector(n:Int):Array[Double]={
      val x=Array.fill(n)(in.readDouble())
      require(x.forall(finite),"invalid array")
      x
    }
    require(in.readInt()==1,"model format")
    val width=in.readInt()
    val n=in.readInt()
    require(width>=0 && width<=32 && n>=0 && n<=4096 && (n>0)==o.rec,"invalid model dimensions")
    val neighbors=new Array[Array[Edge]](n)
    val articles=Array.tabulate(n){i=>
      val a=Article(in.readUTF(),in.readUTF(),in.readInt(),in.readInt(),vector(if(o.trainable)width else 0))
      require(a.total>0 && a.pos>=0 && a.pos<=a.total,"invalid item counts")
      val degree=in.readInt()
      require(degree>=0 && degree<=100,"invalid neighbor size")
      neighbors(i)=Array.fill(degree){
        val e=Edge(in.readInt(),in.readDouble())
        require(e.to>=0 && e.to<n && finite(e.similarity),"invalid item edge")
        e
      }
      a
    }
    val linear=if(o.trainable){
      val d=if(o.rec)5+3*width else width
      val lr=Linear(vector(d),vector(d),vector(StudioNetwork(d,o.hidden,o.factors).count),o.binary,o.hidden,o.factors)
      require(lr.scale.forall(_>0),"invalid scaling")
      Some(lr)
    } else None
    require(in.available()==0,"unexpected trailing bytes")
    Saved(width,Catalog(articles,neighbors),linear)
  }
}
