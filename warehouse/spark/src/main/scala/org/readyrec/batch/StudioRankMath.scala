package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import org.apache.spark.rdd.RDD
import org.apache.spark.storage.StorageLevel
import scala.collection.JavaConverters._
import scala.util.hashing.MurmurHash3

/** The engine is a pure Spark SQL / RDD implementation. No Python, UDF text
  * or separately installed training package is loaded by a model request. */
private[batch] object StudioRankMath {
  val routes = Set("popular", "content", "itemcf")
  val supervised = Set("rank_lr","rank_mlp","rank_fm")
  val single = Set("logistic","linear","mlp","fm")
  val algorithms = routes ++ supervised ++ single + "hybrid"
  def finite(x: Double): Boolean = java.lang.Double.isFinite(x)
  final case class Options(algorithm:String, channels:Vector[String], k:Int, pool:Int, limit:Int,
      epochs:Int, rate:Double, l2:Double, tolerance:Double, intercept:Boolean, loss:String,
      threshold:Double, positive:Double, ratio:Int, seed:Int, huber:Double, hidden:Vector[Int]=Vector.empty, factors:Int=0) {
    def rec: Boolean = !single(algorithm)
    def trainable: Boolean = !rec || supervised(algorithm)
    def binary: Boolean = algorithm != "linear"
  }

  def options(config:JsonNode):Options = {
    val alg=config.path("algorithm").asText("")
    val p=config.path("params")
    require(algorithms(alg) && p.isObject, "unsupported Spark algorithm")
    def int(k:String, lo:Int, hi:Int):Int = {
      val v=p.path(k)
      require(v.isIntegralNumber && v.canConvertToInt && v.asInt>=lo && v.asInt<=hi,"invalid "+k)
      v.asInt
    }
    def number(k:String, lo:Double, hi:Double):Double = {
      val v=p.path(k)
      require(v.isNumber && finite(v.asDouble) && v.asDouble>=lo && v.asDouble<=hi,"invalid "+k)
      v.asDouble
    }
    require(Seq("forest","search").forall(k=> !p.hasNonNull(k)) && p.path("selector").asText("").isEmpty &&
      Seq("clusters","variance","correlation").forall(k=>p.path(k).asDouble(0)==0), "unsupported Spark parameters")
    val rec= !single(alg)
    val trainable= !rec || supervised(alg)
    val binary=alg!="linear"
    val rs=p.path("routes").elements.asScala.map(_.asText("")).toVector
    val multi=alg=="hybrid" || supervised(alg)
    if(multi) require(p.path("routes").isArray && rs.size>=2 && rs.size<=3 &&
      rs.distinct==rs && rs.forall(routes), "invalid recall routes")
    else require(rs.isEmpty,"unexpected recall routes")
    val k=if(rec) int("top_k",1,20) else 0
    val limit=if(rec) int("group_limit",1,20) else 0
    val pool=if(rec) int("pool",k,if(alg=="popular")30 else if(alg=="content")50 else 100) else 0
    if(!rec) require(Seq("top_k","group_limit","pool").forall(k=>p.path(k).asInt(0)==0),"unexpected recommendation options")
    val loss=p.path("loss").asText("")
    if(trainable) require(if(binary) loss=="bce" else Set("mse","mae","huber")(loss),"invalid objective")
    else require(loss.isEmpty && Seq("epochs","learning_rate","tolerance","l2").forall(k=>p.path(k).asDouble(0)==0) &&
      !p.path("intercept").asBoolean(false),"unexpected optimizer")
    if(!binary || !trainable) require(Seq("negative_ratio","threshold","positive_weight","seed").forall(k=>p.path(k).asDouble(0)==0),"unexpected binary options")
    if(loss!="huber") require(p.path("huber").asDouble(0)==0,"unexpected Huber threshold")
    val hidden=p.path("hidden").elements.asScala.map{v=>
      require(v.isIntegralNumber && v.canConvertToInt && v.asInt>=2 && v.asInt<=128,"invalid hidden layer")
      v.asInt
    }.toVector
    if(alg=="mlp" || alg=="rank_mlp")require(p.path("hidden").isArray && hidden.nonEmpty && hidden.size<=3)
    else require(!p.hasNonNull("hidden"))
    val factors=if(alg=="fm" || alg=="rank_fm")int("factors",1,16) else {require(p.path("factors").asInt(0)==0);0}
    Options(alg,if(multi) rs else if(rec)Vector(alg) else Vector.empty,k,pool,limit,
      if(trainable)int("epochs",1,200) else 0, if(trainable)number("learning_rate",Double.MinPositiveValue,1) else 0,
      if(trainable)number("l2",0,10) else 0, if(trainable)number("tolerance",0,1) else 0,
      p.path("intercept").asBoolean(false),loss,
      if(trainable && binary)number("threshold",Double.MinPositiveValue,Math.nextDown(1.0)) else 0,
      if(trainable && binary)number("positive_weight",Double.MinPositiveValue,1000) else 0,
      if(trainable && binary)int("negative_ratio",0,100) else 0, if(trainable && binary)int("seed",0,Int.MaxValue) else 0,
      if(loss=="huber") number("huber",Double.MinPositiveValue,Double.MaxValue) else 0,hidden,factors)
  }

  final case class Event(id:String,user:String,item:String,group:String,time:Long,known:Long,
      fold:Int,y:Double,w:Double,x:Array[Double])
  final case class Point(id:String,x:Array[Double],y:Double,w:Double)
  final case class Linear(mean:Array[Double],scale:Array[Double],beta:Array[Double],binary:Boolean,
      hidden:Vector[Int]=Vector.empty,factors:Int=0) {
    private val network=StudioNetwork(mean.length,hidden,factors)
    require(beta.length==network.count)
    @transient private lazy val passes=new ThreadLocal[network.Pass] {
      override def initialValue():network.Pass=new network.Pass
    }
    def score(x:Array[Double]):Double = {
      require(x.length==mean.length,"model feature width mismatch")
      val x0=Array.tabulate(x.length)(j=>(x(j)-mean(j))/scale(j))
      val z=passes.get().forward(x0,beta)
      require(finite(z),"non-finite prediction")
      if(binary)1.0/(1.0+math.exp(-z)) else z
    }
  }
  private def loss(y:Double,s:Double,o:Options):Double = {
    val e=s-y
    o.loss match {
      case "bce" => if(y==1) -math.log(math.max(1e-15,s)) else -math.log(math.max(1e-15,1-s))
      case "mae" => math.abs(e)
      case "huber" => if(math.abs(e)<=o.huber)e*e/2 else (math.abs(e)-o.huber/2)*o.huber
      case _ => e*e
    }
  }

  /** Stable weighted parallel moments. Only positive-weight training observations
    * are passed in, before observed-negative sampling and class reweighting. */
  private final class Moments(d:Int) extends Serializable {
    val mean=new Array[Double](d)
    val m2=new Array[Double](d)
    var mass=0.0
    var pos=0L
    var neg=0L
    def add(p:Point):Moments = {
      if(p.y==1)pos+=1 else neg+=1
      mass+=p.w
      var j=0
      while(j<d){
        val diff=p.x(j)-mean(j)
        mean(j)+=diff*(p.w/mass)
        m2(j)+=p.w*diff*(p.x(j)-mean(j))
        j+=1
      }
      this
    }
    def merge(b:Moments):Moments = {
      if(b.mass>0){
        val total=mass+b.mass
        var j=0
        while(j<d){
          val diff=b.mean(j)-mean(j)
          m2(j)+=b.m2(j)+diff*diff*(mass/total)*b.mass
          mean(j)+=diff*(b.mass/total)
          j+=1
        }
        mass=total
        pos+=b.pos
        neg+=b.neg
      }
      this
    }
  }

  private def plus(a:Array[Double],b:Array[Double]):Array[Double]={
    var i=0
    while(i<a.length){a(i)+=b(i);i+=1}
    a
  }

  /** Exact full-batch updates, one bounded vector returned per partition.
    * The verification pass scores the last update, not its predecessor. */
  def fit(rows:RDD[Point],d:Int,o:Options):(Linear,Map[String,Double]) = {
    val train=rows.persist(StorageLevel.MEMORY_AND_DISK)
    try {
      val moments=train.treeAggregate(new Moments(d))((a,r)=>a.add(r),(a,b)=>a.merge(b))
      require(finite(moments.mass) && moments.mass>0 && (!o.binary || moments.pos>0 && moments.neg>0),"invalid training classes")
      val mean=moments.mean
      val scale=moments.m2.map(v=>if(v==0)1.0 else math.sqrt(v/moments.mass))
      require(mean.forall(finite) && scale.forall(v=>finite(v) && v>0),"invalid training moments")
      val cap=moments.pos*o.ratio.toLong
      val samples=if(o.binary && cap>0 && cap<moments.neg){
        val negatives=train.filter(_.y==0).sortBy(r=>(MurmurHash3.stringHash(r.id,o.seed),r.id))
          .zipWithIndex().filter(_._2<cap).keys
        train.filter(_.y==1).union(negatives)
      } else train
      val normalized=samples.map{ r=>
        val x=Array.tabulate(d)(j=>(r.x(j)-mean(j))/scale(j))
        val w=if(o.binary && r.y==1)r.w*o.positive else r.w
        require(finite(w) && w>0 && x.forall(finite),"invalid scaled input")
        Point("",x,r.y,w)
      }.persist(StorageLevel.MEMORY_AND_DISK)
      try {
        val network=StudioNetwork(d,o.hidden,o.factors)
        val beta=network.initial(o.seed)
        val size=beta.length
        var done=false
        var step=0
        var prev=Double.PositiveInfinity
        var current=0.0
        var mass=0.0
        while(!done){
          val coef=beta.clone()
          val grad=normalized.mapPartitions{ it=>
            val g=new Array[Double](size+2)
            val pass=new network.Pass
            it.foreach{ r=>
              var score=pass.forward(r.x,coef)
              require(finite(score),"non-finite logit")
              if(o.binary) score=1.0/(1.0+math.exp(-score))
              val e=score-r.y
              val derivative=o.loss match{
                case "mae"=>math.signum(e)
                case "huber"=>math.max(-o.huber,math.min(o.huber,e))
                case "mse"=>2*e
                case _=>e
              }
              pass.backward(r.w*derivative,coef,g,o.intercept)
              g(size)+=r.w
              g(size+1)+=loss(r.y,score,o)*r.w
            }
            Iterator.single(g)
          }.treeReduce(plus)
          mass=grad(size)
          current=grad(size+1)/mass
          require(grad.forall(finite) && mass>0 && finite(current),"optimizer diverged")
          done=step>=o.epochs || (step>=2 && math.abs(current-prev)<=o.tolerance)
          if(!done){
            var j=0
            while(j<beta.length){
              beta(j)-=o.rate*(grad(j)/mass+(if(network.bias(j))0.0 else o.l2*beta(j)))
              j+=1
            }
            require(beta.forall(finite),"invalid model coefficients")
            prev=current
            step+=1
          }
        }
        val metrics=Map("train/loss"->current,"train/epochs"->step.toDouble,
          "train/weight"->mass,"train/dimensions"->d.toDouble,"train/parameters"->size.toDouble) ++
          (if(o.binary) Map("train/positives"->moments.pos.toDouble,
            "train/negatives"->(if(cap>0)math.min(cap,moments.neg)else moments.neg).toDouble) else Map.empty[String,Double])
        (Linear(mean,scale,beta,o.binary,o.hidden,o.factors),metrics)
      } finally normalized.unpersist(false)
    } finally train.unpersist(false)
  }

  /** Count weighted AUC ties within equal-score groups. Only fixed-size
    * partition summaries reach the driver, never validation or test rows. */
  private def auc(scores:RDD[(Double,Double,Double)]):Option[Double]={
    val chunks=scores.map{case(s,y,w)=>(s,if(y==1)(w,0.0)else(0.0,w))}
      .reduceByKey((a,b)=>(a._1+b._1,a._2+b._2)).sortByKey()
      .mapPartitions{it=>
        var p=0.0;var n=0.0;var wins=0.0
        it.foreach{case(_, (pos,neg))=>wins+=pos*(n+neg*0.5);p+=pos;n+=neg}
        Iterator.single((p,n,wins))
      }.collect()
    var pos=0.0;var neg=0.0;var wins=0.0
    chunks.foreach{case(p,n,w)=>wins+=w+neg*p;pos+=p;neg+=n}
    if(pos>0 && neg>0)Some(wins/pos/neg)else None
  }

  def evaluate(rows:RDD[Event],model:Linear,o:Options):Map[String,Double]={
    val scores=rows.map(r=>(model.score(r.x),r.y,r.w)).persist(StorageLevel.MEMORY_AND_DISK)
    try{
      val t=scores.mapPartitions{it=>
        val a=new Array[Double](10)
        it.foreach{case(s,y,w)=>
          a(0)+=w
          a(1)+=w*loss(y,s,o)
          if(o.binary){
            val i=if(s>=o.threshold){if(y==1)2 else 3}else{if(y==1)4 else 5}
            a(i)+=w
          }else{
            val e=s-y
            a(2)+=w*math.abs(e)
            a(3)+=w*e*e
            val delta=y-a(4)
            a(4)+=delta*w/a(0)
            a(5)+=delta*w*(y-a(4))
          }
        }
        Iterator.single(a)
      }.collect()
      var total=0.0;var avg=0.0;var dev=0.0
      if(!o.binary)t.filter(_(0)>0).foreach{a=>
        val diff=a(4)-avg
        dev+=a(5)+diff*diff*(total/(total+a(0)))*a(0)
        total+=a(0)
        avg+=diff*a(0)/total
      }
      val a=t.foldLeft(new Array[Double](10))(plus)
      val mass=a(0)
      if(mass==0)Map.empty
      else if(!o.binary)Map("loss"->a(1)/mass,"mae"->a(2)/mass,"mse"->a(3)/mass,"rmse"->math.sqrt(a(3)/mass)) ++
        (if(dev>0)Map("r2"->(1-a(3)/dev))else Map.empty[String,Double])
      else{
        val tp=a(2);val fp=a(3);val fn=a(4);val tn=a(5)
        val m=scala.collection.mutable.Map("loss"->a(1)/mass,"logloss"->a(1)/mass,
          "accuracy"->(tp+tn)/mass,"tp"->tp,"tn"->tn,"fp"->fp,"fn"->fn)
        if(tp+fp>0)m("precision")=tp/(tp+fp)
        if(tp+fn>0)m("recall")=tp/(tp+fn)
        if(2*tp+fp+fn>0)m("f1")=2*tp/(2*tp+fp+fn)
        auc(scores).foreach(v=>m("auc")=v)
        m.toMap
      }
    } finally scores.unpersist(false)
  }
}
