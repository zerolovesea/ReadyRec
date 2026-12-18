package org.readyrec.batch

import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.spark.ml.Transformer
import org.apache.spark.ml.classification.{RandomForestClassifier,RandomForestClassificationModel}
import org.apache.spark.ml.clustering.{KMeans,KMeansModel}
import org.apache.spark.ml.evaluation.{BinaryClassificationEvaluator,RegressionEvaluator}
import org.apache.spark.ml.functions.vector_to_array
import org.apache.spark.ml.linalg.{Vector=>MLVector,Vectors}
import org.apache.spark.ml.regression.{RandomForestRegressor,RandomForestRegressionModel}
import org.apache.spark.rdd.RDD
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.sql.functions._
import org.apache.spark.storage.StorageLevel
import scala.collection.mutable
import scala.util.hashing.MurmurHash3

/** Spark ML native estimators for single-target forests and Euclidean KMeans.
  * Model writers/loaders are fixed in code, never chosen by a request path. */
object StudioTrees {
  private val json=new ObjectMapper()
  private val methods=Set("forest_classifier","forest_regressor","kmeans")
  def supports(config:JsonNode):Boolean=methods(config.path("algorithm").asText)
  private def finite(x:Double):Boolean=java.lang.Double.isFinite(x)
  private case class Settings(alg:String,seed:Int,k:Int,epochs:Int,tolerance:Double,
    trees:Int,depth:Int,leaf:Int,rows:Double,cols:Double,cap:Int,bootstrap:Boolean,
    threshold:Double,positive:Double,ratio:Int) {
    def binary:Boolean=alg=="forest_classifier"
    def cluster:Boolean=alg=="kmeans"
  }
  private def options(config:JsonNode):Settings={
    val alg=config.path("algorithm").asText
    val p=config.path("params")
    val f=p.path("forest")
    val cluster=alg=="kmeans"
    val binary=alg=="forest_classifier"
    require(methods(alg) && p.isObject,"invalid native Spark algorithm")
    def int(node:JsonNode,key:String,low:Int,high:Int):Int={
      val v=node.path(key)
      require(v.isIntegralNumber && v.canConvertToInt && v.asInt>=low && v.asInt<=high,"invalid "+key)
      v.asInt
    }
    def fraction(node:JsonNode,key:String,max:Double=1.0):Double={
      val v=node.path(key)
      require(v.isNumber && v.asDouble>0 && v.asDouble<=max,"invalid "+key)
      v.asDouble
    }
    def zero(node:JsonNode,keys:String*):Unit=keys.foreach{k=>
      require(!node.has(k) || (node.path(k).isNumber && node.path(k).asDouble==0),"unused "+k)
    }
    zero(p,"top_k","pool","group_limit","factors","variance","correlation","learning_rate","l2","huber")
    require(!p.hasNonNull("search") && p.path("selector").asText("").isEmpty &&
      p.path("routes").size()==0 && !p.path("intercept").asBoolean)
    val seed=int(p,"seed",0,Int.MaxValue)
    val loss=p.path("loss").asText("")
    if(!binary)zero(p,"negative_ratio","positive_weight","threshold")
    if(cluster){
      require(!p.hasNonNull("forest") && loss.isEmpty)
      val tol=p.path("tolerance")
      require(tol.isNumber && tol.asDouble>=0 && tol.asDouble<=1)
      Settings(alg,seed,int(p,"clusters",2,32),int(p,"epochs",1,200),tol.asDouble,
        0,0,0,0,0,0,false,0,1,0)
    }else{
      zero(p,"clusters","epochs","tolerance")
      zero(f,"patience","contamination","review_budget")
      require(f.isObject && !f.path("permutation").asBoolean && f.path("bootstrap").isBoolean)
      require(loss==(if(binary)"bce" else "mse"))
      val leaf=int(f,"min_leaf",1,32768)
      Settings(alg,seed,0,0,0,int(f,"trees",1,100),int(f,"depth",1,10),leaf,
        fraction(f,"row_fraction"),fraction(f,"column_fraction"),int(f,"max_samples",2*leaf,65536),
        f.get("bootstrap").asBoolean,if(binary)fraction(p,"threshold",Math.nextDown(1.0))else 0,
        if(binary)fraction(p,"positive_weight",1000)else 1,if(binary)int(p,"negative_ratio",0,100)else 0)
    }
  }

  final case class Point(id:String,split:String,time:Long,known:Long,label:Double,weight:Double,
      features:MLVector,width:Int)
  private def points(features:DataFrame,o:Settings,width:Int=0):RDD[Point]={
    features.select("id","split","time","known","label","weight","x").rdd.map{r=>
      require(!r.anyNull && r.getString(0).nonEmpty && r.getString(0).length<=256)
      val x=r.getSeq[java.lang.Double](6)
      require(x.nonEmpty && x.length<=32 && (width==0 || x.length==width) && x.forall(v=>v!=null && finite(v)),"invalid native features")
      val y=r.getDouble(4)
      val w=r.getDouble(5)
      require(finite(y) && (!o.binary || y==0 || y==1) && finite(w) && w>=0 && r.getLong(2)<=r.getLong(3),"invalid native sample")
      Point(r.getString(0),r.getString(1),r.getLong(2),r.getLong(3),y,w,Vectors.dense(x.map(_.doubleValue).toArray),x.size)
    }
  }
  private case class Input(width:Int,total:Long,pos:Long,neg:Long)
  private def check(data:DataFrame,out:mutable.Map[String,Double]):Input={
    val rows=data.groupBy("split").agg(count("*"),min("time"),max("time"),max("known"),min("width"),max("width"),
      sum(when(col("weight")>0,1L).otherwise(0L)),sum(when(col("weight")>0 && col("label")===1.0,1L).otherwise(0L)))
      .limit(4).collect().map(r=>r.getString(0)->r).toMap
    require(rows.keySet==Set("train","valid","test") && rows.values.map(_.getLong(1)).sum<=2000000,"invalid native folds")
    val t=rows("train")
    val width=t.getInt(5)
    var previous:Option[(Long,Long)]=None
    for(k<-Seq("train","valid","test")){
      val r=rows(k)
      require(r.getInt(5)==width && r.getInt(6)==width && previous.forall{case(last,known)=>last<r.getLong(2) && known<=r.getLong(2)},
        "feature drift or fold leakage")
      previous=Some((r.getLong(3),r.getLong(4)))
      out(k+"/rows")=r.getLong(1).toDouble
    }
    require(t.getLong(7)>0,"empty training input")
    out("train/input_width")=width.toDouble
    out("train/dimensions")=width.toDouble
    Input(width,t.getLong(7),t.getLong(8),t.getLong(7)-t.getLong(8))
  }

  private def sampled(rows:RDD[Point],info:Input,o:Settings,out:mutable.Map[String,Double]):RDD[Point]={
    val effective=rows.filter(r=>r.split=="train" && r.weight>0)
    if(!o.binary)return effective
    require(info.pos>0 && info.neg>0,"both classes are required")
    val limit=if(o.ratio>0)math.min(info.neg,info.pos*o.ratio)else info.neg
    out("train/positives")=info.pos.toDouble
    out("train/negatives")=limit.toDouble
    val chosen=if(limit==info.neg)effective else {
      val neg=effective.filter(_.label==0).sortBy(r=>(MurmurHash3.stringHash(r.id,o.seed),r.id))
        .zipWithIndex().filter(_._2<limit).keys
      effective.filter(_.label==1).union(neg)
    }
    chosen.map{r=>
      val w=if(r.label==1)r.weight*o.positive else r.weight
      require(finite(w) && w>0,"invalid class weight")
      r.copy(weight=w)
    }
  }

  private def fit(train:DataFrame,o:Settings,dst:String,out:mutable.Map[String,Double]):Unit={
    val n=train.count()
    if(o.cluster){
      require(n>=o.k,"insufficient active samples")
      val km=new KMeans().setK(o.k).setSeed(o.seed).setMaxIter(o.epochs).setTol(o.tolerance)
        .setWeightCol("weight").setDistanceMeasure("euclidean").fit(train)
      require(km.clusterCenters.size==o.k,"not enough distinct centers")
      out("train/clusters")=km.clusterCenters.size.toDouble
      out("train/epochs")=km.summary.numIter.toDouble
      km.write.save(dst)
    }else{
      val rate=math.min(o.rows,o.cap.toDouble/n)
      require(math.min(n*o.rows,o.cap.toDouble)>=2*o.leaf,"insufficient expected tree sample")
      val columns=if(o.cols==1.0)"all" else o.cols.toString
      out("train/trees")=o.trees.toDouble
      out("train/subsampling_rate")=rate
      if(o.binary){
        val model=new RandomForestClassifier().setSeed(o.seed).setWeightCol("weight")
          .setMaxDepth(o.depth).setMinInstancesPerNode(o.leaf).setMaxMemoryInMB(96)
          .setNumTrees(o.trees).setSubsamplingRate(rate).setBootstrap(o.bootstrap)
          .setFeatureSubsetStrategy(columns).fit(train)
        require(model.numClasses==2)
        model.write.save(dst)
      }else{
        new RandomForestRegressor().setSeed(o.seed).setWeightCol("weight")
          .setMaxDepth(o.depth).setMinInstancesPerNode(o.leaf).setMaxMemoryInMB(96)
          .setNumTrees(o.trees).setSubsamplingRate(rate).setBootstrap(o.bootstrap)
          .setFeatureSubsetStrategy(columns).fit(train).write.save(dst)
      }
    }
  }

  private def load(o:Settings,path:String,d:Int):Transformer=o.alg match{
    case "forest_classifier" =>
      val model=RandomForestClassificationModel.load(path)
      require(model.numClasses==2 && model.numFeatures==d && model.trees.length==o.trees)
      model
    case "forest_regressor" =>
      val model=RandomForestRegressionModel.load(path)
      require(model.numFeatures==d && model.trees.length==o.trees)
      model
    case "kmeans" =>
      val model=KMeansModel.load(path)
      require(model.clusterCenters.length==o.k && model.clusterCenters.forall(v=>v.size==d && v.toArray.forall(finite)))
      model
  }
  private def score(model:Transformer,df:DataFrame):DataFrame={
    val result=model.transform(df)
    model match{
      case _:RandomForestClassificationModel=>result.withColumn("score",vector_to_array(col("probability"))(1))
      case _:RandomForestRegressionModel=>result.withColumn("score",col("prediction"))
      case k:KMeansModel=>
        val centers=k.clusterCenters
        val squared=udf((x:MLVector,i:Int)=>Vectors.sqdist(x,centers(i)))
        result.withColumn("score",col("prediction").cast("double")+1.0)
          .withColumn("distance2",squared(col("features"),col("prediction")))
    }
  }

  private def evaluate(pred:DataFrame,o:Settings,out:mutable.Map[String,Double]):Unit={
    val w=col("weight")
    val y=col("label")
    val s=col("score")
    val loss=if(o.cluster)col("distance2")
      else if(o.binary) -log(greatest(lit(1e-15),when(y===1.0,s).otherwise(lit(1.0)-s)))
      else (s-y)*(s-y)
    val extra=if(o.cluster)Seq(sum(w*sqrt(loss))) else if(o.binary){
      val hit=s>=o.threshold
      Seq(hit && y===1,hit && y===0,!hit && y===1,!hit && y===0).map(b=>sum(when(b,w).otherwise(0.0)))
    }else Seq(sum(w*abs(s-y)))
    val stats=pred.groupBy("split").agg(sum(w),(Seq(sum(w*loss))++extra):_*).collect()
    stats.foreach{r=>
      val key=r.getString(0)
      val mass=r.getDouble(1)
      require(mass>0 && finite(mass))
      val mean=r.getDouble(2)/mass
      def save(k:String,v:Double):Unit=out(key+"/"+k)=v
      save("weight",mass);save("loss",mean)
      if(o.cluster){
        save("within_ss",r.getDouble(2))
        save("mean_distance",r.getDouble(3)/mass)
      }else if(o.binary){
        val tp=r.getDouble(3); val fp=r.getDouble(4); val fn=r.getDouble(5); val tn=r.getDouble(6)
        save("logloss",mean);save("accuracy",(tp+tn)/mass)
        save("tp",tp);save("fp",fp);save("fn",fn);save("tn",tn)
        if(tp+fp>0)save("precision",tp/(tp+fp))
        if(tp+fn>0)save("recall",tp/(tp+fn))
        if(2*tp+fp+fn>0)save("f1",2*tp/(2*tp+fp+fn))
        if(tp+fn>0 && fp+tn>0){
          val auc=new BinaryClassificationEvaluator().setWeightCol("weight").setRawPredictionCol("score").setNumBins(0)
          save("auc",auc.evaluate(pred.where(col("split")===key)))
        }
      }else{
        save("mae",r.getDouble(3)/mass);save("mse",mean);save("rmse",math.sqrt(mean))
        val r2=new RegressionEvaluator().setPredictionCol("score").setWeightCol("weight").setMetricName("r2")
          .evaluate(pred.where(col("split")===key))
        if(finite(r2))save("r2",r2)
      }
    }
  }

  private def digest(bytes:Array[Byte]):String=MessageDigest.getInstance("SHA-256").digest(bytes).map("%02x".format(_)).mkString
  private def checksum(fs:FileSystem,base:Path):String={
    val md=MessageDigest.getInstance("SHA-256")
    val buf=new Array[Byte](65536)
    var files=0;var total=0L
    def read(path:Path,prefix:String,depth:Int):Unit={
      require(depth<=4)
      val parts=fs.listStatus(path).sortBy(_.getPath.getName)
      require(parts.nonEmpty && parts.length<=512)
      parts.foreach{f=>
        val name=prefix+f.getPath.getName
        require(!f.isSymlink)
        if(f.isDirectory)read(f.getPath,name+"/",depth+1)
        else{
          files+=1;total+=f.getLen
          require(f.isFile && files<=512 && total<=128L*1024*1024,"native model budget exceeded")
          md.update((name+":"+f.getLen+":").getBytes(StandardCharsets.UTF_8))
          val in=fs.open(f.getPath)
          try{var n=in.read(buf);while(n>=0){md.update(buf,0,n);n=in.read(buf)}}finally in.close()
        }
      }
    }
    read(base,"",0)
    md.digest().map("%02x".format(_)).mkString
  }

  def train(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):Map[String,Double]={
    import spark.implicits._
    val o=options(config)
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    require(!fs.exists(root),"model already exists")
    val path=new Path(root,"native")
    val rows=points(features,o).persist(StorageLevel.MEMORY_AND_DISK_SER)
    val out=mutable.Map.empty[String,Double]
    try{
      val info=check(rows.toDF(),out)
      val train=sampled(rows,info,o,out).toDF().persist(StorageLevel.MEMORY_AND_DISK)
      try{
        fit(train,o,path.toString,out)
        val hash=checksum(fs,path)
        val model=load(o,path.toString,info.width)
        val gains=model match{
          case m:RandomForestClassificationModel=>m.featureImportances.toArray
          case m:RandomForestRegressionModel=>m.featureImportances.toArray
          case _=>Array.empty[Double]
        }
        gains.indices.foreach(i=>out("train/importance_"+i)=gains(i))
        val all=train.unionByName(rows.filter(r=>r.split!="train" && r.weight>0).toDF())
        val scored=score(model,all).persist(StorageLevel.MEMORY_AND_DISK)
        try evaluate(scored,o,out) finally scored.unpersist(false)
        require(out.values.forall(finite) && out.contains("train/loss"),"invalid native measurements")
        val meta=json.createObjectNode().put("format",1).put("algorithm",o.alg).put("width",info.width)
          .put("config_digest",digest(o.toString.getBytes(StandardCharsets.UTF_8))).put("model_digest",hash)
        val stream=fs.create(new Path(root,"manifest.json"),false)
        try stream.write(json.writeValueAsBytes(meta)) finally stream.close()
        out.toMap
      }finally train.unpersist(false)
    } finally rows.unpersist(false)
  }

  def predict(spark:SparkSession,features:DataFrame,config:JsonNode,modelRoot:String):DataFrame={
    import spark.implicits._
    val o=options(config)
    val root=new Path(modelRoot)
    val fs=root.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val path=new Path(root,"native")
    val manifest=new Path(root,"manifest.json")
    require(fs.getFileStatus(manifest).getLen<=4096)
    val stream=fs.open(manifest)
    val meta=try json.readTree(stream) finally stream.close()
    val width=meta.path("width").asInt
    require(meta.path("format").asInt==1 && meta.path("algorithm").asText==o.alg && width>=1 && width<=32 &&
      meta.path("config_digest").asText==digest(o.toString.getBytes(StandardCharsets.UTF_8)) &&
      meta.path("model_digest").asText==checksum(fs,path),"native model binding mismatch")
    val model=load(o,path.toString,width)
    val reason=if(o.cluster)"CLUSTER" else if(o.binary)"PROBABILITY" else "REGRESSION"
    score(model,points(features,o,width).toDF()).select(col("id").as("subject"),lit("").as("item"),
      lit(reason).as("reason"),lit(1).as("rank"),col("score"))
  }
}
