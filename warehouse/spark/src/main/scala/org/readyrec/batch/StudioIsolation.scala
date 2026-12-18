package org.readyrec.batch

import java.io.{ByteArrayInputStream,ByteArrayOutputStream,DataInputStream,DataOutputStream}
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.util.Random
import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.spark.{HashPartitioner,Partitioner,RangePartitioner}
import org.apache.spark.rdd.RDD
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.storage.StorageLevel
import scala.collection.mutable

/** Isolation trees fitted on bounded, exact samples. The driver receives trees,
  * fold statistics and rank summaries only. No feature vector leaves Spark. */
object StudioIsolation {
  private val algorithm="isolation_forest"
  private val json=new ObjectMapper
  private val folds=Seq("train","valid","test")
  private def finite(x:Double):Boolean=java.lang.Double.isFinite(x)
  def supports(config:JsonNode):Boolean=config.path("algorithm").asText==algorithm

  private case class Settings(seed:Int,trees:Int,depth:Int,rows:Double,cols:Double,
                              cap:Int,contamination:Double,budget:Int)
  private def options(config:JsonNode):Settings={
    val p=config.path("params")
    val f=p.path("forest")
    require(supports(config) && f.isObject)
    def int(n:JsonNode,name:String,min:Int,max:Int):Int={
      val v=n.path(name)
      require(v.isIntegralNumber && v.canConvertToInt && v.asInt>=min && v.asInt<=max,"invalid "+name)
      v.asInt
    }
    def fraction(name:String,max:Double=1.0):Double={
      val v=f.path(name)
      require(v.isNumber && v.asDouble>0 && v.asDouble<=max,"invalid "+name)
      v.asDouble
    }
    def zero(node:JsonNode,keys:String*):Unit=keys.foreach{k=>
      require(!node.has(k) || (node.path(k).isNumber && node.path(k).asDouble==0),"unused "+k)
    }
    zero(p,"top_k","pool","group_limit","factors","variance","correlation","learning_rate","l2",
      "huber","negative_ratio","positive_weight","threshold","clusters","epochs","tolerance")
    zero(f,"patience")
    require(p.path("loss").asText("").isEmpty && p.path("selector").asText("").isEmpty &&
      !p.hasNonNull("search") && p.path("hidden").size()==0 && p.path("routes").size()==0 &&
      !p.path("intercept").asBoolean && f.path("bootstrap").isBoolean && !f.path("bootstrap").asBoolean &&
      !f.path("permutation").asBoolean && int(f,"min_leaf",1,1)==1,"unsupported isolation options")
    Settings(int(p,"seed",0,Int.MaxValue),int(f,"trees",1,100),int(f,"depth",1,10),
      fraction("row_fraction"),fraction("column_fraction"),int(f,"max_samples",2,1024),
      fraction("contamination",0.5),if(f.has("review_budget"))int(f,"review_budget",0,100000) else 0)
  }

  private case class Point(id:String,fold:String,time:Long,known:Long,positive:Boolean,
                           active:Boolean,x:Array[Double])
  private def points(features:DataFrame,o:Settings,width:Int=0):RDD[Point]={
    features.select("id","split","time","known","label","weight","x").rdd.map{r=>
      require(!r.anyNull && r.getString(0).nonEmpty && r.getString(0).length<=256 && folds.contains(r.getString(1)))
      val x=r.getSeq[java.lang.Double](6)
      require(x.nonEmpty && x.length<=32 && (width==0 || x.length==width) && x.forall(v=>v!=null && finite(v)),
        "invalid anomaly features")
      val y=r.getDouble(4)
      val w=r.getDouble(5)
      require((w==0 || w==1) && finite(y) && (o.budget==0 || y==0 || y==1) &&
        r.getLong(2)<=r.getLong(3),"invalid anomaly sample")
      Point(r.getString(0),r.getString(1),r.getLong(2),r.getLong(3),y==1,w==1,x.map(_.doubleValue).toArray)
    }
  }
  private case class Fold(size:Long,active:Long,width:Int,first:Long,last:Long,known:Long){
    def merge(b:Fold):Fold={
      require(width==b.width,"feature width drift")
      Fold(size+b.size,active+b.active,width,math.min(first,b.first),math.max(last,b.last),math.max(known,b.known))
    }
  }
  private def check(rows:RDD[Point]):Map[String,Fold]={
    val stats=rows.map(r=>r.fold->Fold(1,if(r.active)1 else 0,r.x.length,r.time,r.time,r.known))
      .reduceByKey(_.merge(_)).collect().toMap
    require(stats.size==3 && stats.values.map(_.size).sum<=2000000L &&
      stats.values.forall(f=>f.width==stats("train").width && f.active>0),"invalid anomaly folds")
    folds.sliding(2).foreach{pair=>
      val a=stats(pair.head)
      val b=stats(pair.last)
      require(a.last<b.first && a.known<=b.first,"anomaly fold leakage")
    }
    stats
  }

  // Expected extra path length within a leaf containing n rows, 2*(H_n - 1).
  private val correction=(2 to 1024).scanLeft(0.0)((sum,n)=>sum+2.0/n).toArray
  private case class Node(column:Int,value:Double,left:Node=null,right:Node=null){
    def path(x:Array[Double]):Double={
      var node=this
      while(node.column>=0)node=if(x(node.column)<=node.value)node.left else node.right
      node.value
    }
  }
  private case class Model(width:Int,samples:Int,trees:Array[Node]){
    def score(x:Array[Double]):Double={
      var sum=0.0;var i=0
      while(i<trees.length){sum+=trees(i).path(x);i+=1}
      math.pow(2.0,-sum/trees.length/correction(samples-1))
    }
  }

  // Floyd's algorithm draws exactly count distinct indices in O(count) space.
  private def draw(o:Settings,n:Int,count:Int):Map[Int,Array[Int]]={
    val rng=new Random(o.seed)
    val selected=mutable.Map.empty[Int,mutable.ArrayBuffer[Int]]
    for(t<-0 until o.trees){
      val seen=mutable.Set.empty[Int]
      for(j<-(n-count) until n){
        val v=rng.nextInt(j+1)
        if(!seen.add(v))seen.add(j)
      }
      require(seen.size==count)
      seen.foreach(i=>selected.getOrElseUpdate(i,mutable.ArrayBuffer.empty[Int])+=t)
    }
    selected.iterator.map{case(i,trees)=>i->trees.toArray}.toMap
  }

  private def grow(rows:Array[Array[Double]],depth:Int,o:Settings,rng:Random):Node={
    val width=rows.head.length
    if(depth<o.depth && rows.length>1){
      val cols=Array.tabulate(width)(identity)
      val limit=math.ceil(o.cols*width).toInt
      var i=0
      while(i<limit){
        val j=i+rng.nextInt(width-i)
        val col=cols(j)
        cols(j)=cols(i);cols(i)=col
        var low=Double.PositiveInfinity;var high=Double.NegativeInfinity
        rows.foreach{x=>low=math.min(low,x(col));high=math.max(high,x(col))}
        if(low<high){
          val a=rng.nextDouble()
          val split=(1-a)*low+a*high
          val cut=if(split>=low && split<high)split else low
          val (left,right)=rows.partition(_(col)<=cut)
          require(left.nonEmpty && right.nonEmpty)
          return Node(col,cut,grow(left,depth+1,o,rng),grow(right,depth+1,o,rng))
        }
        i+=1
      }
    }
    Node(-1,depth+correction(rows.length-1))
  }

  private def fit(rows:RDD[Point],train:Fold,o:Settings):Model={
    val n=train.active.toInt
    val count=math.min(o.cap,math.ceil(o.rows*n).toInt)
    require(count>=2,"insufficient anomaly samples")
    val selected=rows.context.broadcast(draw(o,n,count))
    // Stable ID order inside a fixed hash partition makes sampling independent
    // of input Parquet layout and executor count. Shuffle only active train rows.
    val ordered=rows.filter(r=>r.active && r.fold=="train").map(r=>r.id->r.x)
      .repartitionAndSortWithinPartitions(new HashPartitioner(1+n/32768))
      .persist(StorageLevel.MEMORY_AND_DISK_SER)
    try{
      val sample=ordered.zipWithIndex().mapPartitions{it=>
        var prev:String=null
        val assignment=selected.value
        it.flatMap{case((id,x),index)=>
          require(prev!=id,"duplicate training ID")
          prev=id
          assignment.get(index.toInt).iterator.flatMap(_.iterator).map(t=>t->x)
        }
      }
      val trees=sample.groupByKey(math.min(o.trees,32)).map{case(t,vectors)=>
        val xs=vectors.toArray
        require(xs.length==count)
        t->grow(xs,0,o,new Random((o.seed.toLong<<32) | t.toLong))
      }.collect().sortBy(_._1)
      require(trees.length==o.trees && trees.indices.forall(i=>trees(i)._1==i))
      Model(train.width,count,trees.map(_._2))
    }finally{ordered.unpersist(false);selected.destroy()}
  }

  // Sort on (-score, ID) but partition by score alone. This keeps all equal
  // scores together for exact average precision, including large ties, without
  // routing the sorted observations through the driver.
  private class Bands(range:RangePartitioner[Double,Boolean]) extends Partitioner {
    override def numPartitions:Int=range.numPartitions
    override def getPartition(key:Any):Int=range.getPartition(key.asInstanceOf[(Double,String)]._1)
  }
  private case class Summary(total:Double,min:Double,max:Double,p50:Double,p95:Double,
                             cut:Double,flags:Long,found:Long,hits:Long,ap:Double)

  private def evaluate(rows:RDD[Point],fold:String,size:Long,model:Model,o:Settings,threshold:Double,
                       out:mutable.Map[String,Double]):Double={
    val train=fold=="train"
    val n=size.toInt
    val scores=rows.filter(r=>r.active && r.fold==fold).map(r=>((-model.score(r.x),r.id),r.positive))
      .persist(StorageLevel.MEMORY_AND_DISK_SER)
    val bands=new Bands(new RangePartitioner[Double,Boolean](2+n/32768,scores.map{case((s,_),y)=>s->y}))
    val ranked=scores.repartitionAndSortWithinPartitions(bands).persist(StorageLevel.MEMORY_AND_DISK_SER)
    try{
      val prefix=ranked.mapPartitions{it=>
        var count=0;var positives=0
        it.foreach{row=>count+=1;if(row._2)positives+=1}
        Iterator.single((count,positives))
      }.collect().scanLeft((0,0)){case((a,b),(c,d))=>(a+c,b+d)}
      require(prefix.last._1==n)
      val positives=prefix.last._2
      def position(q:Double):Int=n-math.ceil(n*q).toInt
      val mid=position(0.50);val high=position(0.95);val boundary=position(1-o.contamination)
      val stats=ranked.mapPartitionsWithIndex{case(part,it)=>
        var i=prefix(part)._1;var tp=prefix(part)._2
        var total=0.0;var min=1.0;var max=0.0;var p50=0.0;var p95=0.0;var cut=0.0
        var flags=0L;var found=0L;var hits=0L;var ap=0.0
        val stream=it.buffered
        while(stream.hasNext){
          val score= -stream.head._1._1
          val first=i;val lastTP=tp
          while(stream.hasNext && -stream.head._1._1==score){
            if(stream.next()._2){
              tp+=1
              if(i<o.budget)hits+=1
            }
            i+=1
          }
          total+=score*(i-first)
          min=math.min(min,score);max=math.max(max,score)
          if(first<=mid && mid<i)p50=score
          if(first<=high && high<i)p95=score
          if(train){
            if(first<=boundary && boundary<i){cut=score;flags=first.toLong}
          }else{
            if(score>threshold){flags+=i-first;found+=tp-lastTP}
            if(positives>0)ap+=tp.toDouble/i*(tp-lastTP)/positives
          }
        }
        Iterator.single(Summary(total,min,max,p50,p95,cut,flags,found,hits,ap))
      }.collect()
      def save(name:String,value:Double):Unit=out(fold+"/"+name)=value
      val min=stats.map(_.min).min
      val max=stats.map(_.max).max
      val flags=stats.map(_.flags).sum
      save("mean_score",stats.map(_.total).sum/n)
      save("flag_rate",flags.toDouble/n)
      if(train){
        require(min<max,"constant anomaly scores")
        val cutoff=stats.map(_.cut).max
        require(cutoff>=min && cutoff<=max)
        out("model/threshold")=cutoff
        cutoff
      }else{
        save("min_score",min);save("max_score",max)
        save("p50",stats.map(_.p50).max);save("p95",stats.map(_.p95).max)
        if(o.budget>0){
          val hits=stats.map(_.hits).sum
          val found=stats.map(_.found).sum
          val budget=math.min(n,o.budget)
          save("review_count",budget.toDouble)
          save("precision@"+o.budget,hits.toDouble/budget)
          if(flags>0)save("precision",found.toDouble/flags)
          if(positives>0){
            save("recall@"+o.budget,hits.toDouble/positives)
            save("recall",found.toDouble/positives)
            save("average_precision",stats.map(_.ap).sum)
          }
        }
        threshold
      }
    }finally{ranked.unpersist(false);scores.unpersist(false)}
  }

  private def encode(model:Model):Array[Byte]={
    val bytes=new ByteArrayOutputStream
    val stream=new DataOutputStream(bytes)
    def put(node:Node):Unit={
      stream.writeByte(node.column)
      stream.writeDouble(node.value)
      if(node.column>=0){put(node.left);put(node.right)}
    }
    stream.writeInt(1);stream.writeInt(model.width);stream.writeInt(model.samples)
    stream.writeInt(model.trees.length)
    model.trees.foreach(put)
    stream.close()
    bytes.toByteArray
  }

  private def decode(bytes:Array[Byte],o:Settings):Model={
    val stream=new DataInputStream(new ByteArrayInputStream(bytes))
    require(stream.readInt()==1)
    val width=stream.readInt()
    val count=stream.readInt()
    require(width>=1 && width<=32 && count>=2 && count<=o.cap && stream.readInt()==o.trees)
    val trees=Array.fill(o.trees){
      var leaves=0
      def get(depth:Int):Node={
        val col=stream.readByte().toInt
        val v=stream.readDouble()
        require(col>= -1 && col<width && finite(v))
        if(col<0){
          leaves+=1
          require(leaves<=count && v>=depth && v<=depth+correction(count-1))
          Node(-1,v)
        }else{
          require(depth<o.depth)
          Node(col,v,get(depth+1),get(depth+1))
        }
      }
      get(0)
    }
    require(stream.read()== -1,"unexpected isolation model data")
    Model(width,count,trees)
  }
  private def write(fs:FileSystem,path:Path,bytes:Array[Byte]):Unit={
    val stream=fs.create(path,false)
    try stream.write(bytes) finally stream.close()
  }
  private def read(fs:FileSystem,path:Path,max:Int):Array[Byte]={
    val len=fs.getFileStatus(path).getLen
    require(len>0 && len<=max)
    val b=new Array[Byte](len.toInt)
    val stream=fs.open(path)
    try{stream.readFully(b);require(stream.read()== -1)}finally stream.close()
    b
  }
  private def digest(o:Settings,cut:Double,bytes:Array[Byte]):String={
    val md=MessageDigest.getInstance("SHA-256")
    md.update((o.toString+"|"+java.lang.Double.toHexString(cut)+"|").getBytes(StandardCharsets.UTF_8))
    md.digest(bytes).map("%02x".format(_)).mkString
  }

  def train(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):Map[String,Double]={
    val o=options(config)
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    require(!fs.exists(root),"model already exists")
    val rows=points(features,o).persist(StorageLevel.MEMORY_AND_DISK_SER)
    try{
      val stats=check(rows)
      val path=new Path(root,"model.bin")
      val bytes=encode(fit(rows,stats("train"),o))
      write(fs,path,bytes)
      val reloaded=read(fs,path,2*1024*1024)
      require(MessageDigest.isEqual(bytes,reloaded),"isolation model write mismatch")
      val model=decode(reloaded,o)
      val out=mutable.Map.empty[String,Double]
      folds.foreach(k=>out(k+"/rows")=stats(k).size.toDouble)
      out("train/input_width")=model.width.toDouble
      out("train/dimensions")=model.width.toDouble
      out("train/samples")=model.samples.toDouble
      out("train/trees")=model.trees.length.toDouble
      val cut=evaluate(rows,"train",stats("train").active,model,o,0,out)
      folds.tail.foreach(k=>evaluate(rows,k,stats(k).active,model,o,cut,out))
      require(out.values.forall(finite))
      val meta=json.createObjectNode().put("format",1).put("algorithm",algorithm).put("width",model.width)
        .put("threshold",cut).put("model_digest",digest(o,cut,reloaded))
      write(fs,new Path(root,"manifest.json"),json.writeValueAsBytes(meta))
      out.toMap
    }finally rows.unpersist(false)
  }

  def predict(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):DataFrame={
    import spark.implicits._
    val o=options(config)
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val meta=json.readTree(read(fs,new Path(root,"manifest.json"),4096))
    val bytes=read(fs,new Path(root,"model.bin"),2*1024*1024)
    val cut=meta.path("threshold").asDouble
    require(meta.path("format").asInt==1 && meta.path("algorithm").asText==algorithm &&
      cut>0 && cut<=1 && meta.path("model_digest").asText==digest(o,cut,bytes),"isolation model binding mismatch")
    val model=decode(bytes,o)
    require(model.width==meta.path("width").asInt)
    points(features,o,model.width).map{r=>
      val score=model.score(r.x)
      StudioRank.Result(r.id,"",if(score>cut)"ANOMALY" else "INLIER",1,score)
    }.toDF()
  }
}
