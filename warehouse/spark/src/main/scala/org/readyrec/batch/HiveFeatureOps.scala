package org.readyrec.batch

import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.time.OffsetDateTime

import com.fasterxml.jackson.databind.JsonNode
import scala.collection.JavaConverters._
import scala.util.control.NonFatal
import StudioFeatures.FeatureRow

/** Sealed Hive projections use the same scalar-v1 expression dialect as the
  * public replay. Operands are bound once to physical or preceding slots.
  * No user SQL or column expression is submitted to the Spark parser. */
private[batch] object HiveFeatureOps {
  private val day = 86400000000L
  private val windows = Set("count","mean","sum")
  private val operators = windows ++ Set("number","log","bucket","hash","cross","missing","sql")
  private val Empty = -1

  // Mirror the original worker's scalar evaluator, including lazy null
  // semantics. Here a missing source column value can also produce SQL NULL.
  final case class Expr(op:String,value:Double,args:Vector[Expr]) {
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


  private val arity = Map(
    0 -> Set("X","Y","NULL","#number","#param"),
    1 -> Set("+","-","ABS","ROUND","CEIL","FLOOR","SQRT","LN","EXP","NOT","IS","IS NOT"),
    2 -> Set("+","-","*","/","POWER","NULLIF","=","!=","<>","<",">","<=",">=","AND","OR"),
    3 -> Set("CASE"))
  private def expression(n:JsonNode,depth:Int):Expr = {
    require(depth<=128 && n.isObject && n.path("op").isTextual,"invalid scalar instructions")
    val op=n.get("op").asText
    val params=n.path("args")
    require(params.isMissingNode || params.isArray)
    val children=params.elements.asScala.map(expression(_,depth+1)).toVector
    require(arity.get(children.size).exists(_(op)) || (op=="COALESCE" && children.nonEmpty),"unsupported scalar instruction")
    val value=n.path("value")
    require(value.isMissingNode || value.isNumber)
    Expr(op,finite(value.asDouble),children)
  }

  final case class Op(kind:String,x:Int,y:Int,days:Int,width:Double,tree:Option[Expr])
  final case class Program(user:Int,item:Int,group:Int,weight:Int,
      time:Int,available:Int,label:Int,ready:Int,kind:String,threshold:Double,delay:Long,until:Long,
      train:Int,valid:Int,needsPayload:Boolean,ops:Vector[Op]) {
    def width:Int=ops.size
  }
  final case class Event(id:Long,values:Array[String],user:String,time:Long,arrived:Long,
      known:Long,label:Double,weight:Double,excluded:Boolean)

  def program(m:JsonNode,names:Vector[String]):Program = {
    def raw(name:String):Int = if(name.isEmpty) Empty else {
      val i=names.indexOf(name)
      require(i>=0,"missing bound column")
      i
    }
    def slot(field:String):Int = raw(m.path(field).asText(""))
    val user=slot("user")
    val item=slot("item")
    val group=slot("group")
    val weight=slot("weight")
    val time=slot("time")
    val available=slot("available")
    val label=slot("label")
    val ready=slot("label_ready")
    val kind=m.path("label_kind").asText
    val delay=m.path("label_window_hours").asLong
    val threshold=m.path("threshold").asDouble
    val cutoff=m.path("as_of_us")
    val train=m.path("train_percent").asInt
    val valid=m.path("valid_percent").asInt
    require(cutoff.isIntegralNumber && cutoff.canConvertToLong && delay>=0 && delay<=87600)
    val until=cutoff.longValue
    require(train>0 && train<99 && valid>0 && valid<99 && train+valid<100)
    require(Set("none","binary","regression")(kind) && (kind=="none")== (label==Empty))
    require(java.lang.Double.isFinite(threshold) && (user<0 || user!=item))
    require(label<0 || !Seq(user,item,group,weight,time,available,ready).contains(label),"label as input")
    require(ready<0 || !Seq(user,item,group,weight).contains(ready),"target availability as input")
    if(available>=0 || until!=Long.MaxValue)require(time>=0)
    if(delay>0 || ready>=0)require(label>=0 && time>=0 && until!=Long.MaxValue)
    def payload(key:Int):Boolean=key>=0 && key!=user && key!=item && key!=time
    def isID(key:Int):Boolean=key>=0 && {
      val name=names(key).toLowerCase(java.util.Locale.ROOT)
      name=="id" || name.endsWith("_id")
    }
    val nodes=m.path("nodes")
    require(nodes.isArray && nodes.size()>0 && nodes.size()<=32)
    val ops=nodes.elements.asScala.zipWithIndex.map{case(n,i)=>
      val op=n.path("op").asText
      require(operators(op),"unsupported feature operator")
      def bind(s:String):Int=if(s.matches("@[0-9]{1,2}")){
        val j=s.tail.toInt
        require(j<i,"feature edge must point to a previous output")
        -2-j
      } else raw(s)
      val x=bind(n.path("x").asText(""))
      val y=bind(n.path("y").asText(""))
      require((op=="count")== (x==Empty) && (op=="sql" || (op=="cross")== (y!=Empty)))
      if(ready>=0)require(x!=ready && y!=ready,"label readiness leakage")
      if(label>=0)require((x!=label || windows(op)) && y!=label,"target leakage")
      val days=n.path("days").asInt
      val width=n.path("width").asDouble
      if(windows(op))require(user>=0 && time>=0 && days>=1 && days<=3650)
      if(op=="bucket")require(width>0 && java.lang.Double.isFinite(width))
      val expr=if(op=="sql"){
        require(!isID(x) && !isID(y),"SQL requires numeric columns")
        Some(expression(n.path("expr"),0))
      }else None
      Op(op,x,y,days,width,expr)
    }.toVector
    val current=group>=0 || weight>=0 || ops.exists(o=> !windows(o.kind) && (payload(o.x)||payload(o.y)))
    Program(user,item,group,weight,time,available,label,ready,kind,threshold,delay*3600000000L,
      until,train,valid,current,ops)
  }

  private def timestamp(s:String):Long = try {
    if(s.contains("T")){
      val t=OffsetDateTime.parse(s.replace(',','.'))
      require(t.getNano%1000==0)
      t.toEpochSecond*1000000L+t.getNano/1000
    }else{
      val n=s.toLong
      require(n>=0 && n<100000000000000000L)
      if(n<100000000000L)n*1000000L else if(n<100000000000000L)n*1000L else n
    }
  }catch{case NonFatal(_)=>throw new IllegalArgumentException("invalid timestamp")}

  private def numeric(s:String):Double = try {
    finite(s.replace("_","").toDouble)
  }catch{case NonFatal(_)=>throw new IllegalArgumentException("invalid numeric cell")}

  private def validID(value:String):Boolean = value.nonEmpty && value.codePointCount(0,value.length)<=128 &&
    !value.exists(c=>Character.isISOControl(c)) && !Character.isWhitespace(value.head) &&
    !Character.isWhitespace(value.last) && !Character.isSpaceChar(value.head) && !Character.isSpaceChar(value.last)
  private def at(row:Array[String],key:Int):String = if(key<0) "" else row(key)

  def event(p:Program,values:Array[String],id:Long):Option[Event] = {
    def read(key:Int):String=at(values,key)
    val t=if(p.time<0)id-1 else timestamp(read(p.time))
    if(t>=p.until)return None
    val user=if(p.user<0)id.toString else read(p.user)
    require(validID(user) && (p.item<0 || validID(read(p.item))),"invalid entity key")
    val arrived=if(p.available<0)t else if(read(p.available).isEmpty)Long.MaxValue else timestamp(read(p.available))
    require(arrived>=t,"payload arrives before decision")
    val missing=(p.label>=0 && read(p.label).isEmpty) || (p.ready>=0 && read(p.ready).isEmpty)
    val known=if(missing)Long.MaxValue else if(p.label<0)arrived else {
      val declared=if(p.ready<0)t else timestamp(read(p.ready))
      require(declared>=t,"premature label")
      math.max(math.max(arrived,t+p.delay),declared)
    }
    val label=if(p.label<0 || missing || known>p.until)0.0 else {
      val y=numeric(read(p.label))
      if(p.kind=="regression")y else if(y>=p.threshold)1.0 else 0.0
    }
    val weight=if(p.weight<0)1.0 else numeric(read(p.weight))
    require(weight>=0,"negative weight")
    val excluded=missing || arrived==Long.MaxValue || (arrived>t && p.needsPayload)
    Some(Event(id,values,user,t,arrived,known,label,weight,excluded))
  }

  /** Fenwick trees index event time. Activation is sorted independently by
    * arrival/label-ready time, preserving delayed history without including
    * peers at the decision timestamp. Addition order matches Go data.window. */
  private def window(rows:Array[Event],op:Op,label:Int,read:Int=>Double,write:(Int,Double)=>Unit):Unit = {
    val size=rows.length
    val sums=new Array[Double](size+1)
    val counts=new Array[Int](size+1)
    val target=op.x>=0 && op.x==label
    def known(i:Int):Long=if(target)rows(i).known else rows(i).arrived
    val order=Array.tabulate(size)(i=>i).sortBy(i=>(known(i),i))
    def prefix(end:Int):(Double,Int)={
      var i=end;var n=0;var sum=0.0
      while(i>0){sum+=sums(i);n+=counts(i);i-=i & -i}
      (sum,n)
    }
    var next=0;var lo=0;var hi=0
    rows.indices.foreach{i=>
      val t=rows(i).time
      while(next<size && known(order(next))<=t){
        val pos=order(next)
        val value=if(op.kind=="count")0.0 else read(pos)
        var j=pos+1
        while(j<=size){sums(j)+=value;counts(j)+=1;j+=j & -j}
        next+=1
      }
      while(hi<i && rows(hi).time<t)hi+=1
      while(lo<hi && rows(lo).time<t-op.days*day)lo+=1
      val (b,n)=prefix(hi)
      val (a,m)=prefix(lo)
      write(i,op.kind match {
        case "count" => (n-m).toDouble
        case "mean" => if(n==m)0.0 else (b-a)/(n-m)
        case _ => b-a
      })
    }
  }

  def transform(rows:Array[Event],p:Program,a:Long,b:Long):Iterator[FeatureRow] = {
    val x=Array.ofDim[Double](rows.length,p.width)
    val md=MessageDigest.getInstance("SHA-256")
    def text(i:Int,key:Int):String=if(key<Empty)numberString(x(i)(-2-key)) else at(rows(i).values,key)
    def number(i:Int,key:Int):Double=if(key<Empty)finite(x(i)(-2-key)) else numeric(text(i,key))
    def nullable(i:Int,key:Int):Double=if(key<Empty)number(i,key) else if(text(i,key).isEmpty)Double.NaN else number(i,key)
    p.ops.zipWithIndex.foreach{case(op,k)=>
      if(windows(op.kind))window(rows,op,p.label,i=>number(i,op.x),(i,v)=>x(i)(k)=v)
      else rows.indices.foreach{i=>
        val v=op.kind match{
          case "number" => number(i,op.x)
          case "log" => val d=number(i,op.x); java.lang.Math.copySign(math.log1p(math.abs(d)),d)
          case "bucket" => math.floor(number(i,op.x)/op.width)
          case "missing" => if(text(i,op.x).isEmpty)1.0 else 0.0
          case "hash" => hash(md,text(i,op.x))
          case "cross" => hash(md,text(i,op.x)+"\u0000"+text(i,op.y))
          case "sql" => finite(op.tree.get.eval(nullable(i,op.x),nullable(i,op.y)))
        }
        require(java.lang.Double.isFinite(v),"invalid operator output")
        x(i)(k)=v
      }
    }
    rows.indices.iterator.flatMap{i=>
      val e=rows(i)
      val (split,deadline)=if(e.time<a)("train",a) else if(e.time<b)("valid",b) else ("test",p.until)
      if(e.excluded || e.known>deadline)None
      else Some(FeatureRow(e.id.toString,e.user,at(e.values,p.item),at(e.values,p.group),
        split,e.time,e.known,e.label,e.weight,x(i).toSeq))
    }
  }
}
