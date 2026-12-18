package org.readyrec.batch

import java.nio.charset.StandardCharsets
import java.security.MessageDigest

import com.fasterxml.jackson.core.JsonParser
import com.fasterxml.jackson.databind.{DeserializationFeature, JsonNode, ObjectMapper}
import org.apache.hadoop.fs.{FileSystem, Path}
import org.apache.spark.sql.{DataFrame, SparkSession}
import org.apache.spark.sql.functions.{broadcast, col}
import org.apache.spark.sql.types.{LongType, StringType, StructType}
import org.apache.spark.storage.StorageLevel

import scala.collection.JavaConverters._

/** Public MovieLens projection only. The driver verifies the signed binding,
  * Spark reads and joins the three relations and executes the transform DAG.
  * The returned dataset has been materialized and checked; its caller owns
  * unpersisting it after training or writing the immutable output.
  */
object StudioFeatures {
  private val mapper = new ObjectMapper().enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION)
    .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)
  private val raw = Set("rating","timestamp","user_id","movie_id","genre","title","tags","interest_a","interest_b")
  private val operators = Set("number","log","hash","missing","cross","bucket","count","mean","sum","sql")
  private val day = 86400000000L

  final case class FeatureRow(id:String,user:String,item:String,group:String,split:String,
    time:Long,known:Long,label:Double,weight:Double,x:Seq[Double])

  private case class Event(id:Long,user:String,item:String,rating:String,stamp:String,
    genre:String,title:String,tags:String,interestA:String,interestB:String) {
    val time:Long = stamp.toLong * 1000000L
    def value(key:String,subject:String):String = key match {
      case "user_id" => subject
      case "movie_id" => item
      case "rating" => rating
      case "timestamp" => stamp
      case "genre" => genre
      case "title" => title
      case "tags" => tags
      case "interest_a" => interestA
      case "interest_b" => interestB
      case "" => ""
      case _ => throw new IllegalArgumentException("unbound public input")
    }
  }

  private case class Expr(op:String,value:Double,args:Vector[Expr]) {
    // Null is internal only. A final null or non-finite value blocks sealing.
    def eval(x:Double,y:Double):Double = {
      def truth(v:Boolean):Double = if (v) 1.0 else 0.0
      def arg(i:Int):Double = args(i).eval(x,y)
      lazy val a = arg(0)
      lazy val b = arg(1)
      op match {
        case "X" => x
        case "Y" => y
        case "#number" | "#param" => value
        case "NULL" => Double.NaN
        case "CASE" => if (!a.isNaN && a != 0) b else arg(2)
        case "IS" => truth(a.isNaN)
        case "IS NOT" => truth(!a.isNaN)
        case "NULLIF" => if (a == b) Double.NaN else a
        case "COALESCE" => args.iterator.map(_.eval(x,y)).find(v => !v.isNaN).getOrElse(Double.NaN)
        case "AND" => if (a == 0 || b == 0) 0 else if (a.isNaN || b.isNaN) Double.NaN else 1
        case "OR" => if (a == 1 || b == 1) 1 else if (a.isNaN || b.isNaN) Double.NaN else 0
        case _ if a.isNaN || (args.size == 2 && b.isNaN) => Double.NaN
        case "NOT" => truth(a == 0)
        case "=" => truth(a == b)
        case "!=" | "<>" => truth(a != b)
        case ">" => truth(a > b)
        case "<" => truth(a < b)
        case ">=" => truth(a >= b)
        case "<=" => truth(a <= b)
        case _ => finite(op match {
          case "+" => if (args.size == 1) a else a+b
          case "-" => if (args.size == 1) -a else a-b
          case "*" => a*b
          case "/" => a/b
          case "ABS" => math.abs(a)
          case "ROUND" => math.signum(a) * math.floor(math.abs(a)+0.5)
          case "CEIL" => math.ceil(a)
          case "FLOOR" => math.floor(a)
          case "SQRT" => math.sqrt(a)
          case "LN" => math.log(a)
          case "EXP" => math.exp(a)
          case "POWER" => math.pow(a,b)
          case "LEAST" => math.min(a,b)
          case "GREATEST" => math.max(a,b)
          case _ => throw new IllegalArgumentException("unsupported scalar opcode")
        })
      }
    }
  }
  private def expression(n:JsonNode,depth:Int):Expr = {
    require(depth <= 128 && n.isObject)
    Expr(n.path("op").asText, n.path("value").asDouble, n.path("args").elements.asScala.map(expression(_,depth+1)).toVector)
  }
  private case class Op(kind:String,x:String,y:String,days:Int,width:Double,tree:Option[Expr])
  private case class Program(ops:Vector[Op],group:String,weight:String,label:String,threshold:Double,
    delay:Long,until:Long,train:Int,valid:Int)
  private def program(manifest:JsonNode,fields:Set[String]):Program = {
    val kind = manifest.path("label_kind").asText
    require(Set("none","regression","binary")(kind))
    val ops = manifest.path("nodes").elements.asScala.zipWithIndex.map { case (n,k) =>
      val op = n.path("op").asText
      val x = n.path("x").asText
      val y = n.path("y").asText
      val window = Set("count","sum","mean")(op)
      def allowed(s:String):Boolean =
        if (s.matches("@[0-9]{1,2}")) s.tail.toInt < k
        else fields(s) && raw(s) && (s != "rating" || window || kind == "none")
      require(operators(op) && (op == "count" || allowed(x)) && (y.isEmpty || allowed(y)), "invalid binding")
      if (window) require(n.path("days").asInt >= 1 && n.path("days").asInt <= 3650)
      if (op == "bucket") require(n.path("width").asDouble > 0)
      if (op == "cross") require(y.nonEmpty)
      val tree = if (op == "sql") Some(expression(n.path("expr"),0)) else None
      Op(op,x,y,n.path("days").asInt,n.path("width").asDouble,tree)
    }.toVector
    val group = manifest.path("group").asText
    val weight = manifest.path("weight").asText
    val delay = manifest.path("label_window_hours").asLong
    val train = manifest.path("train_percent").asInt
    val valid = manifest.path("valid_percent").asInt
    require(ops.nonEmpty && ops.size <= 32 && delay >= 0 && delay <= 87600)
    require(train > 0 && valid > 0 && train + valid < 100)
    require(Set("","movie_id","genre","tags","title")(group) && (group.isEmpty || fields(group)))
    require(weight.isEmpty || weight == "timestamp" || (weight == "rating" && kind == "none"))
    Program(ops,group,weight,kind,manifest.path("threshold").asDouble,delay*3600000000L,
      manifest.path("as_of_us").longValue,train,valid)
  }

  private def finite(v:Double):Double = {
    require(math.abs(v) <= 1e100, "invalid scalar result")
    v
  }
  private def hash(md:MessageDigest,text:String):Double = {
    val b = md.digest(text.getBytes(StandardCharsets.UTF_8))
    ((b(0)&255)*16777216L + (b(1)&255)*65536L + (b(2)&255)*256L + (b(3)&255)) / 4294967296.0
  }
  private def numberString(d:Double):String = {
    val decimal = java.math.BigDecimal.valueOf(d).stripTrailingZeros()
    val exp = decimal.precision - decimal.scale - 1
    if (exp >= 6 || exp < -4) {
      val exponent = if (exp<0) "-" else "+"
      decimal.movePointLeft(exp).stripTrailingZeros().toPlainString+"e"+exponent+
        (if (math.abs(exp)<10) "0" else "")+math.abs(exp)
    } else if (d == 0 && java.lang.Double.doubleToRawLongBits(d)<0) "-0"
    else decimal.toPlainString
  }

  // Each subject is ordered by decision time then stable source ordinal.
  // The prefix tree follows the Go addition order. Query [t-window,t) and
  // additionally require the label delay to have elapsed before including it.
  private def transform(rows:Array[Event],copy:Int,p:Program,a:Long,b:Long):Iterator[FeatureRow] = {
    val subject = rows.head.user + (if (copy == 0) "" else "_"+copy)
    val x = Array.ofDim[Double](rows.length,p.ops.size)
    val md = MessageDigest.getInstance("SHA-256")
    def text(i:Int,key:String):String =
      if (key.startsWith("@")) numberString(x(i)(key.tail.toInt)) else rows(i).value(key,subject)
    def number(i:Int,key:String):Double =
      if (key.startsWith("@")) finite(x(i)(key.tail.toInt)) else finite(text(i,key).toDouble)
    p.ops.zipWithIndex.foreach { case (op,k) =>
      if (Set("count","mean","sum")(op.kind)) {
        val tree = new Array[Double](rows.length+1)
        val delay = if (op.x == "rating" && p.label != "none") p.delay else 0L
        def prefix(end:Int):Double = {
          var j=end
          var sum=0.0
          while (j>0) { sum+=tree(j); j-=j & -j }
          sum
        }
        var lo=0
        var hi=0
        rows.indices.foreach { i =>
          val time=rows(i).time
          while (hi<i && rows(hi).time<time && rows(hi).time+delay<=time) {
            if (op.kind!="count") {
              val value=number(hi,op.x)
              var j=hi+1
              while (j<tree.length) { tree(j)+=value; j+=j & -j }
            }
            hi+=1
          }
          while (lo<hi && rows(lo).time < time-op.days*day) lo+=1
          x(i)(k) = if (hi==lo) 0.0 else if (op.kind=="count") (hi-lo).toDouble
            else (prefix(hi)-prefix(lo)) / (if (op.kind=="mean") (hi-lo).toDouble else 1.0)
        }
      } else rows.indices.foreach { i =>
        val value = op.kind match {
          case "hash" => hash(md,text(i,op.x))
          case "cross" => hash(md,text(i,op.x)+"\u0000"+text(i,op.y))
          case "missing" => if (text(i,op.x).isEmpty) 1.0 else 0.0
          case "number" => number(i,op.x)
          case "log" => val n=number(i,op.x); java.lang.Math.copySign(math.log1p(math.abs(n)),n)
          case "bucket" => math.floor(number(i,op.x)/op.width)
          case "sql" => finite(op.tree.get.eval(number(i,op.x),if (op.y.isEmpty) Double.NaN else number(i,op.y)))
          case _ => throw new IllegalArgumentException("unsupported feature")
        }
        require(java.lang.Double.isFinite(value))
        x(i)(k)=value
      }
    }
    rows.indices.iterator.flatMap { i =>
      val event=rows(i)
      val (split,deadline) = if (event.time<a) ("train",a) else if (event.time<b) ("valid",b) else ("test",p.until)
      val known=event.time+p.delay
      if (known>deadline) None else {
        val label=if (p.label=="none") 0.0 else if (p.label=="regression") event.rating.toDouble
          else if (event.rating.toDouble>=p.threshold) 1.0 else 0.0
        val weight=if (p.weight.isEmpty) 1.0 else number(i,p.weight)
        Some(FeatureRow((event.id+100000L*copy).toString,subject,event.item,event.value(p.group,subject),
          split,event.time,known,label,weight,x(i).toSeq))
      }
    }
  }

  private def checked(fs:FileSystem,path:Path,digest:String,manifest:Boolean=false):Array[Byte] = {
    val status=fs.getFileStatus(path)
    require(status.isFile && status.getLen>0 && status.getLen <= (if (manifest) 1<<20 else 20<<20))
    val stream=fs.open(path)
    val h=MessageDigest.getInstance("SHA-256")
    val buf=new Array[Byte](if (manifest) status.getLen.toInt else 65536)
    try {
      if (manifest) {stream.readFully(buf);h.update(buf)}
      else Iterator.continually(stream.read(buf)).takeWhile(_ >= 0).foreach(n=>h.update(buf,0,n))
      require(h.digest().map("%02x".format(_)).mkString==digest,"studio source digest mismatch")
      buf
    } finally stream.close()
  }

  private def verify(df:DataFrame,m:JsonNode,copies:Int):Unit = {
    val counts=df.groupBy("split").count().collect().map(row=>row.getString(0)->row.getLong(1)).toMap
    require(counts.keySet==Set("train","valid","test"))
    counts.foreach { case (k,n)=> require(n==m.path("counts").path(k).asLong*copies,"studio fold count mismatch") }
    val refs=m.path("references").elements.asScala.toVector
    require(refs.nonEmpty && refs.length<=15)
    val ids=refs.map(_.path("id").asText)
    val observed=df.where(col("id").isin(ids:_*)).collect().map(r=>r.getAs[String]("id")->r).toMap
    require(observed.size==refs.size)
    refs.foreach { ref =>
      val actual=observed(ref.path("id").asText)
      for (field<-Seq("user","item","group","split")) require(actual.getAs[String](field)==ref.get(field).asText,"studio identity mismatch")
      for (field<-Seq("time","known")) require(actual.getAs[Long](field)==ref.get(field).asLong,"studio timestamp mismatch")
      for (field<-Seq("weight","label")) require(actual.getAs[Double](field)==ref.get(field).asDouble,"studio target mismatch")
      val values=actual.getAs[Seq[Double]]("x")
      require(values.size==ref.get("x").size())
      values.indices.foreach { i =>
        val expected=ref.get("x").get(i).asDouble
        require(math.abs(values(i)-expected)<=1e-10*math.max(1.0,math.abs(expected)),"studio feature mismatch at port "+i)
      }
    }
  }

  def run(spark:SparkSession,root:String,copies:Int):DataFrame = {
    require(Set(1,10,18)(copies))
    val base=new Path(root)
    require(base.isAbsolute && Set("hdfs","file")(base.toUri.getScheme))
    val fs=base.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val expected=spark.conf.get("spark.readyrec.studio.featureDigest")
    val m=mapper.readTree(checked(fs,new Path(base,"feature.json"),expected,true))
    require(m.path("format").asInt==1)
    def source(name:String,columns:String*):DataFrame={
      val path=new Path(base,name+".jsonl")
      checked(fs,path,m.path("sources").path(name+".jsonl").asText(""))
      val schema=columns.foldLeft(new StructType)((s,c)=>s.add(c,if(c=="rid") LongType else StringType))
      spark.read.schema(schema).option("mode","FAILFAST").json(path.toString)
    }
    val users=source("users","user_id","interest_a","interest_b")
    val movies=source("movies","movie_id","genre","title","tags")
    var joined=source("ratings","rid","user_id","movie_id","rating","timestamp")
    val remaining=scala.collection.mutable.Map("users"->("user_id",users),"movies"->("movie_id",movies))
    m.path("joins").elements.asScala.foreach { join =>
      val (key,dim)=remaining.remove(join.path("right").asText).get
      val kind=join.path("kind").asText
      require(join.path("left").asText=="ratings" && join.path("key").asText==key && join.path("foreign").asText==key && Set("left","inner")(kind))
      joined=joined.join(broadcast(dim),Seq(key),kind)
    }
    val fields=joined.columns.toSet
    val p=program(m,fields)
    val partitions=math.max(4,math.min(64,spark.sparkContext.defaultParallelism*2))
    val events=joined.rdd.map { row =>
      def get(key:String):String = if (fields(key)) row.getAs[String](key) else ""
      Event(row.getAs[Long]("rid"),get("user_id"),get("movie_id"),get("rating"),get("timestamp"),
        get("genre"),get("title"),get("tags"),get("interest_a"),get("interest_b"))
    }.filter(_.time<p.until).persist(StorageLevel.MEMORY_AND_DISK)
    try {
      val total=events.count()
      require(total>=3 && total<=100000)
      val ia=if (total<10) total-2 else math.max(1L,total*p.train/100)
      val ib=if (total<10) total-1 else math.max(2L,total*(p.train+p.valid)/100)
      val cuts=events.map(_.time).sortBy(t=>t,true,partitions).zipWithIndex()
        .filter { case (_,i)=>i==ia-1 || i==ib-1 }.collect().map(_.swap).toMap
      val ta=cuts(ia-1)
      val tb=cuts(ib-1)
      val (a,b)=events.map(e=>(if (e.time>ta) e.time else p.until, if (e.time>tb) e.time else p.until))
        .fold((p.until,p.until))((x,y)=>(math.min(x._1,y._1),math.min(x._2,y._2)))
      require(a<b && b<p.until,"missing temporal fold")
      val rows=events.groupBy(_.user,partitions).flatMap { case (_,history)=>
        val ordered=history.toArray.sortBy(e=>(e.time,e.id))
        require(ordered.length<=1682)
        (0 until copies).iterator.flatMap(copy=>transform(ordered,copy,p,a,b))
      }
      val output=spark.createDataFrame(rows).persist(StorageLevel.MEMORY_AND_DISK)
      try {verify(output,m,copies);output} catch {case e:Throwable => output.unpersist();throw e}
    } finally events.unpersist()
  }
}
