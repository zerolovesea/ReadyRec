package org.readyrec.batch

import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import com.fasterxml.jackson.databind.node.{ArrayNode,ObjectNode}
import java.nio.file.{Files,Paths,StandardCopyOption}
import java.security.MessageDigest
import java.time.Instant
import org.apache.hadoop.fs.{FileSystem,Path}
import org.apache.hadoop.fs.permission.FsPermission
import org.apache.spark.scheduler.{SparkListener,SparkListenerTaskEnd}
import org.apache.spark.sql.{DataFrame,Row,SparkSession}
import org.apache.spark.sql.functions._
import org.apache.spark.storage.StorageLevel

/** Trusted client driver. Inputs are function parameters, never SQL or executable files. */
object StudioGraph {
  val json=new ObjectMapper()
  def main(args:Array[String]):Unit={
    require(args.length==1)
    val dir=Paths.get(args(0))
    val req=json.readTree(Files.readAllBytes(dir.resolve("request.json")))
    val action=req.path("phase").asText()
    val builder=SparkSession.builder().config("spark.hadoop.fs.permissions.umask-mode","077")
    val spark=if(Set("deliver","check")(action)) builder.enableHiveSupport().getOrCreate() else builder.getOrCreate()
    try {
      val sc=spark.sparkContext
      require(sc.master=="yarn" && sc.getConf.get("spark.yarn.queue")=="default")
      require(sc.applicationId.matches("application_[0-9]+_[0-9]+"))
      val driver=new StudioGraph(spark,req,dir)
      driver.execute()
    } finally spark.stop()
  }
}
private final class StudioMeasure extends SparkListener {
  private var tasks,retries,peak,heap,spill,read,write,cpu,maxMs,sumMs=0L
  override def onTaskEnd(e:SparkListenerTaskEnd):Unit=synchronized {
    val m=e.taskMetrics
    if(m!=null){
      tasks+=1
      if(e.taskInfo.attemptNumber>0)retries+=1
      peak=math.max(peak,m.peakExecutionMemory)
      if(e.taskExecutorMetrics!=null)heap=math.max(heap,e.taskExecutorMetrics.getMetricValue("JVMHeapMemory"))
      spill+=m.diskBytesSpilled
      read+=m.shuffleReadMetrics.totalBytesRead
      write+=m.shuffleWriteMetrics.bytesWritten
      cpu+=m.executorCpuTime
      maxMs=math.max(maxMs,m.executorRunTime)
      sumMs+=m.executorRunTime
    }
  }
  def add(node:ObjectNode):Unit=synchronized {
    node.put("tasks",tasks).put("retries",retries).put("peak_execution_memory_bytes",peak)
      .put("peak_heap_bytes",heap).put("spill_bytes",spill).put("shuffle_read_bytes",read)
      .put("shuffle_write_bytes",write).put("executor_cpu_ms",cpu/1000000L)
      .put("max_task_ms",maxMs).put("mean_task_ms",sumMs.toDouble/math.max(1,tasks))
  }
}
private final class StudioGraph(spark:SparkSession,req:JsonNode,dir:java.nio.file.Path) {
  import StudioGraph.json
  private def string(name:String)=req.path(name).asText("")
  private val sc=spark.sparkContext
  private val fs=FileSystem.get(sc.hadoopConfiguration)
  private val job=string("id")
  private val attempt=string("attempt")
  private val phase=string("phase")
  private val config=req.get("config")
  private val hive=req.path("hive").asBoolean(false)
  private val copies=req.path("rows").asInt/100000
  private val root=new Path(fs.getWorkingDirectory,"readyrec-"+job)
  private val folder=new Path(root,attempt)
  private val source=new Path(folder,"input")
  private val result=json.createObjectNode().put("id",job).put("phase",phase).put("attempt",attempt).put("app",sc.applicationId)
  private val stats=result.putObject("metrics")
  private val begin=System.nanoTime()
  private def elapsed(start:Long)=(System.nanoTime()-start)/1000000L
  private def save(name:String,bytes:Array[Byte]):Unit={
    Files.write(dir.resolve(name+".tmp"),bytes)
    Files.move(dir.resolve(name+".tmp"),dir.resolve(name),StandardCopyOption.ATOMIC_MOVE,StandardCopyOption.REPLACE_EXISTING)
  }
  private def step(name:String):Unit=save("step",name.getBytes("UTF-8"))
  private def file(where:Path):String=where.toString
  private def artifact(paths:Path*):String={
    val md=MessageDigest.getInstance("SHA-256")
    val buf=new Array[Byte](131072)
    paths.foreach { path=>
      def walk(p:Path,depth:Int):Array[org.apache.hadoop.fs.FileStatus]={
        require(depth<=6)
        val entries=fs.listStatus(p)
        require(entries.length<=512 && entries.forall(f=> !f.isSymlink))
        entries.flatMap(f=>if(f.isDirectory)walk(f.getPath,depth+1) else Array(f))
      }
      val files=walk(path,0).sortBy(_.getPath.toString)
      require(files.nonEmpty && files.length<=512)
      files.foreach { f=>
        require(f.isFile && !f.isSymlink && f.getLen<=1024L*1024*1024)
        md.update((f.getPath.toString.substring(path.toString.length+1)+":"+f.getLen+":").getBytes("UTF-8"))
        val in=fs.open(f.getPath)
        try { var n=in.read(buf);while(n>=0){md.update(buf,0,n);n=in.read(buf)} } finally in.close()
      }
    }
    md.digest.map("%02x".format(_)).mkString
  }
  private def rows(data:DataFrame):Unit={
    val out=result.putArray("rows")
    data.take(10).foreach{r=>
      val fields=out.addArray()
      r.toSeq.foreach(v=>fields.add(v.toString))
    }
  }
  private def prepare():Unit={
    require(job.matches("g_[a-f0-9]{32}") && attempt.matches("a_[a-f0-9]{32}") && fs.getUri.getScheme=="hdfs")
    val owner=new Path(root,"OWNER")
    if(!fs.exists(root)){
      require(phase=="train" || phase=="benchmark")
      require(fs.mkdirs(root,new FsPermission("700")))
      val f=fs.create(owner,false)
      try f.writeUTF(job) finally f.close()
    }
    val in=fs.open(owner)
    try require(in.readUTF()==job) finally in.close()
    require(!fs.exists(folder) && fs.mkdirs(folder,new FsPermission("700")))
    if(phase=="train" || phase=="benchmark"){
      step("features")
      require(fs.mkdirs(source))
      val names=if(hive)Seq("feature.json") else Seq("ratings.jsonl","users.jsonl","movies.jsonl","feature.json")
      names.foreach { name=>
        fs.copyFromLocalFile(false,false,new Path(dir.resolve(name).toUri),new Path(source,name))
      }
      spark.conf.set("spark.readyrec.studio.featureDigest",string("feature_digest"))
    }
  }
  private lazy val torch=new StudioTorch(spark,fs,req,dir,save)
  private def train():Unit={
    val start=System.nanoTime()
    val x=if(hive)HiveFeatures.run(spark,file(source),1) else StudioFeatures.run(spark,file(source),copies)
    val frozen=new Path(folder,"features")
    try x.write.parquet(file(frozen)) finally x.unpersist(true)
    stats.put("features_ms",elapsed(start))
    step("fit")
    val t=System.nanoTime()
    val model=new Path(folder,"model")
    val frame=spark.read.parquet(file(frozen))
    val measured=if(config.has("gpu"))torch.train(frame,source,model,result)
      else if(StudioSelection.supports(config))StudioSelection.train(spark,frame,config,file(model))
      else StudioModels.train(spark,frame,config,file(model))
    measured.foreach{case (k,v)=> stats.put(k,v)}
    val counts=Seq("train","valid","test").map { name=>
      val n=measured(name+"/rows").toLong
      stats.put(name+"_rows",n);n
    }
    stats.put("rows",counts.sum).put("fit_ms",elapsed(t))
    result.put("model_digest",artifact(frozen,model))
  }
  private def coverage(data:DataFrame,params:JsonNode,target:ObjectNode,node:Option[StudioCascade.Node]=None):Unit={
    val k=node.map(_.limit).getOrElse(math.max(1,params.path("top_k").asInt))
    val ok=length(col("subject"))>0 && length(col("reason"))>0 && !isnan(col("score")) &&
      abs(col("score"))<=Double.MaxValue && col("rank").between(0,k) &&
      (col("rank")>0 || (col("item")==="" && col("reason")==="NO_CANDIDATE"))
    val grouped=data.groupBy("subject").agg(count(lit(1)).as("n"),countDistinct("rank").as("r"),
      countDistinct("item").as("i"),min("rank").as("first"),max("rank").as("last"),min(when(ok,1).otherwise(0)).as("ok"))
    val valid=col("ok")===1 && col("n")===col("r") && col("n")===col("i") &&
      ((col("first")===1 && col("last")===col("n")) || (col("last")===0 && col("n")===1))
    val v=grouped.agg(count(lit(1)),sum("last"),sum(when(col("last")===0,1).otherwise(0)),
      sum(when(col("last")<k,1).otherwise(0)),min(when(valid,1).otherwise(0))).head()
    require(v.getLong(0)>0 && (v.getLong(1)>0 || node.exists(n=> !n.last)) && v.getInt(4)==1,
      "invalid ranks or duplicates")
    target.put("subjects",v.getLong(0)).put("result_rows",v.getLong(1)).put("empty",v.getLong(2)).put("short",v.getLong(3))
  }
  private def predict():Unit={
    step("predict")
    require(string("train_id").matches("a_[0-9a-f]{32}"))
    val input=new Path(root,string("train_id"))
    val frozen=new Path(input,"features")
    val model=new Path(input,"model")
    require(artifact(frozen,model)==string("model_digest"))
    val features=spark.read.parquet(file(frozen))
    val dst=new Path(folder,"predictions")
    val node=Option(req.get("cascade")).filterNot(_.isNull).map(c=>StudioCascade.node(c,config))
    val pools=node.flatMap(n=>StudioCascade.prepare(spark,n,stats,{edge=>
      val parent=new Path(new Path(root,edge.attempt),"predictions")
      require(artifact(parent)==edge.digest,"upstream output digest mismatch")
      spark.read.parquet(file(parent))
    }))
    try {
      val predictions=node match {
        case Some(n) if config.has("gpu")=>StudioCascade.gpu(spark,features,n,pools,torch.predict(model,pools))
        case Some(n)=>StudioCascade.cpu(spark,features,config,file(model),n,pools)
        case None if config.has("gpu")=>torch.predict(model)
        case None=>StudioModels.predict(spark,features,config,file(model))
      }
      predictions.write.parquet(file(dst))
    } finally pools.foreach(_.unpersist(false))
    val data=spark.read.parquet(file(dst))
    coverage(data,config.get("params"),stats,node)
    val key=if(config.get("params").path("top_k").asInt>0)"user" else "id"
    val keys=features.select(col(key).as("subject")).distinct()
    require(keys.count()==stats.path("subjects").asLong && keys.except(data.select("subject")).isEmpty)
    rows(data.where(col("rank")>0).select("subject","item","rank","score","reason").orderBy("subject","rank"))
    result.put("model_digest",string("model_digest")).put("output_digest",artifact(dst))
    stats.put("predict_ms",elapsed(begin))
  }
  private def delivery():Unit={
    step(phase)
    require(string("predict_id").matches("a_[0-9a-f]{32}"))
    val input=new Path(new Path(root,string("predict_id")),"predictions")
    require(artifact(input)==string("output_digest"))
    val data=spark.read.parquet(file(input)).where(col("rank")>0)
    val (sql,preview)=StudioDelivery.execute(spark,root,folder,req,data,stats)
    result.put("output_digest",string("output_digest")).put("delivery_id",string("delivery_id")).put("sql",sql)
    rows(preview)
  }
  private def benchmark():Unit={
    step("benchmark")
    val output=result.putArray("benchmarks")
    for(n<-Seq(1,10,18);round<-1 to 3;algo<-0 to 2){
      val measurement=new StudioMeasure
      sc.addSparkListener(measurement)
      val start=System.nanoTime()
      val record=json.createObjectNode()
      record.put("rows",n*100000).put("algorithm",algo).put("round",round)
      val path=new Path(folder,s"case-${n}-$round-$algo")
      val cfg=config.deepCopy[ObjectNode]()
      if(algo<2){
        cfg.put("algorithm",if(algo==0)"popular" else "content")
        val p=cfg.putObject("params")
        p.put("top_k",config.get("params").path("top_k").asInt)
          .put("group_limit",config.get("params").path("group_limit").asInt)
          .put("pool",math.min(30,config.get("params").path("pool").asInt)).put("timeout",3600)
        p.putArray("routes")
      }
      val features=StudioFeatures.run(spark,file(source),n)
      try{
        record.put("features_ms",elapsed(start))
        val fit=System.nanoTime()
        val fitMetrics=StudioModels.train(spark,features,cfg,file(path))
        record.put("fit_ms",elapsed(fit))
        val t=System.nanoTime()
        val data=StudioModels.predict(spark,features,cfg,file(path))
        coverage(data,cfg.get("params"),record)
        require(record.get("subjects").asLong==fitMetrics("index/subjects").toLong)
        record.put("predict_ms",elapsed(t))
      }finally {features.unpersist(true);sc.removeSparkListener(measurement)}
      measurement.add(record)
      record.put("total_ms",elapsed(start))
      output.add(record)
      save("progress.json",json.writeValueAsBytes(output))
    }
  }
  def execute():Unit={
    val measure=new StudioMeasure
    sc.addSparkListener(measure)
    prepare()
    phase match {
      case "train"=>train()
      case "predict"=>predict()
      case "deliver"|"check"=>delivery()
      case "benchmark"=>benchmark()
      case _=>throw new IllegalArgumentException("unregistered phase")
    }
    measure.add(stats)
    stats.put("total_ms",elapsed(begin))
    save("result.json",json.writeValueAsBytes(result))
  }
}
