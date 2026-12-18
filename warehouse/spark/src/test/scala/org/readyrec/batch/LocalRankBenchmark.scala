package org.readyrec.batch

import java.lang.management.ManagementFactory
import java.nio.file.Paths
import java.util.Locale
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

import com.fasterxml.jackson.databind.ObjectMapper
import com.fasterxml.jackson.databind.node.ObjectNode
import org.apache.spark.scheduler.{SparkListener, SparkListenerJobEnd, SparkListenerTaskEnd}
import org.apache.spark.sql.{DataFrame, SparkSession}
import org.apache.spark.sql.functions._

/** Opt-in offline batch acceptance. No site descriptor, production driver,
  * remote submissions or writes to the workspace database are involved. */
object LocalRankBenchmark {
  private val json = new ObjectMapper()
  private def elapsed(t:Long):Long = (System.nanoTime()-t)/1000000

  private final class Monitor extends SparkListener {
    private val jobs = scala.collection.mutable.Set.empty[Int]
    private var tasks, retries, timeSum, longest, memorySpill, diskSpill, execution, heap = 0L
    private val sampler = Executors.newSingleThreadScheduledExecutor()
    private def sample():Unit = synchronized {
      heap = math.max(heap,ManagementFactory.getMemoryMXBean.getHeapMemoryUsage.getUsed)
    }
    def start():Unit = {
      sampler.scheduleAtFixedRate(new Runnable { def run():Unit = sample() },0,50,TimeUnit.MILLISECONDS)
    }
    def stop():Unit = sampler.shutdownNow()
    override def onJobEnd(e:SparkListenerJobEnd):Unit = synchronized {
      jobs += e.jobId
      notifyAll()
    }
    override def onTaskEnd(e:SparkListenerTaskEnd):Unit = synchronized {
      val m=e.taskMetrics
      tasks+=1
      if(e.taskInfo.attemptNumber>0)retries+=1
      if(m!=null){
        timeSum+=m.executorRunTime
        longest=math.max(longest,m.executorRunTime)
        execution=math.max(execution,m.peakExecutionMemory)
        memorySpill+=m.memoryBytesSpilled
        diskSpill+=m.diskBytesSpilled
      }
    }
    def finish(expected:Array[Int],out:ObjectNode):Unit = synchronized {
      val started=System.nanoTime()
      while(!expected.forall(jobs) && elapsed(started)<10000)wait(100)
      require(expected.nonEmpty && expected.forall(jobs) && tasks>0 && timeSum>0,"missing Spark counters")
      out.put("tasks",tasks).put("retries",retries).put("peak_heap_bytes",heap)
        .put("peak_execution_bytes",execution).put("memory_spill_bytes",memorySpill)
        .put("disk_spill_bytes",diskSpill).put("longest_task_ms",longest)
        .put("mean_task_ms",timeSum.toDouble/tasks).put("task_skew",longest.toDouble*tasks/timeSum)
    }
  }

  private def verify(data:DataFrame,result:DataFrame,alg:String,n:Int,out:ObjectNode):Unit = {
    val known=data.select(col("user").as("subject"),col("item"))
    val subjects=known.select("subject").distinct()
    val catalog=data.where(col("split")==="train").select("item","group").distinct()
    val valid=when(col("rank")===0,col("reason")==="NO_CANDIDATE" && col("item")==="" && col("score")===0)
      .otherwise(col("reason")===alg.toUpperCase(Locale.ROOT) && length(col("item"))>0 &&
        col("score").between(0.0,if(alg=="rank_lr")1.0 else Double.MaxValue))
    val grouped=result.groupBy("subject").agg(count("*").as("n"),countDistinct("item").as("items"),
      countDistinct("rank").as("ranks"),min("rank").as("lo"),max("rank").as("hi"),
      min(when(valid,1).otherwise(0)).as("ok"))
    val check=col("n")===col("items") && col("n")===col("ranks") && col("ok")===1 &&
      ((col("lo")===1 && col("hi")===col("n") && col("hi")<=20) || (col("hi")===0 && col("n")===1))
    val totals=grouped.agg(count("*"),sum("hi"),sum(when(col("hi")===0,1).otherwise(0)),
      sum(when(col("hi")<20,1).otherwise(0)),min(when(check,1).otherwise(0))).head()
    require(totals.getLong(0)==943*n && totals.getInt(4)==1,"broken coverage, rank or score")
    require(subjects.except(result.select("subject")).count()==0,"missing subject")
    val items=result.where(col("rank")>0)
    require(items.join(known,Seq("subject","item"),"left_semi").count()==0,"already seen")
    val kinds=items.join(broadcast(catalog),Seq("item"),"left").groupBy("subject","group").count()
    require(kinds.where(col("group").isNull || col("count")>5).count()==0,"catalog or group limit")
    out.put("subjects",totals.getLong(0)).put("results",totals.getLong(1))
      .put("empty",totals.getLong(2)).put("short",totals.getLong(3))
  }

  def main(args:Array[String]):Unit = {
    require(args.length==3 && args.head.startsWith("file:"))
    val spark=SparkSession.builder().getOrCreate()
    val sc=spark.sparkContext
    require(sc.master.matches("local\\[[1-8]\\]") && sc.hadoopConfiguration.get("fs.defaultFS")=="file:///")
    sc.setLogLevel("WARN")
    spark.conf.set("spark.readyrec.studio.featureDigest",args(1))
    val root=Paths.get(args(2))
    try for(n<-Seq(1,10,18); round<-1 to 3; alg<-Seq("popular","content","rank_lr")){
      val run=s"$n-$round-$alg"
      sc.setJobGroup(run,run)
      val cfg=StudioRankSpec.config(alg)
      val p=cfg.get("params").asInstanceOf[ObjectNode]
      p.put("pool",30).put("top_k",20).put("group_limit",5)
      if(alg=="rank_lr")p.put("learning_rate",0.1).put("tolerance",0.0001)
      val out=json.createObjectNode().put("algorithm",alg).put("rows",n*100000).put("round",round)
        .put("master",sc.master).put("heap_limit",Runtime.getRuntime.maxMemory())
        .put("partitions",spark.conf.get("spark.sql.shuffle.partitions").toInt)
        .put("spark",spark.version).put("java",System.getProperty("java.version"))
      val probe=new Monitor
      sc.addSparkListener(probe)
      probe.start()
      try {
        val start=System.nanoTime()
        val base=root.resolve(run)
        val model=base.resolve("model").toUri.toString
        val features=base.resolve("features").toUri.toString
        val f=StudioFeatures.run(spark,args(0),n)
        try f.write.parquet(features) finally f.unpersist(true)
        val data=spark.read.parquet(features)
        out.put("features_ms",elapsed(start))
        val fit=System.nanoTime()
        val m=StudioModels.train(spark,data,cfg,model)
        require(m("train/rows")==80003*n && m("valid/rows")==9997*n && m("test/rows")==10000*n)
        require(m("train/input_width")==5 && m("index/subjects")==943*n && m("test/subjects")==147*n)
        if(alg=="rank_lr")require(m("train/epochs")==5 && m("train/dimensions")==20)
        out.put("fit_ms",elapsed(fit)).put("ndcg",m("test/ndcg@20")).put("test_subjects",m("test/subjects"))
        val predict=System.nanoTime()
        val result=StudioModels.predict(spark,data,cfg,model).cache()
        try verify(data,result,alg,n,out) finally result.unpersist(true)
        out.put("predict_ms",elapsed(predict)).put("total_ms",elapsed(start))
        probe.finish(sc.statusTracker.getJobIdsForGroup(run),out)
        println("MEASURE "+out.toString)
      } finally {
        probe.stop()
        sc.removeSparkListener(probe)
        sc.clearJobGroup()
        spark.catalog.clearCache()
      }
    } finally spark.stop()
  }
}
