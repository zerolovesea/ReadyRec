package org.readyrec.batch

import java.lang.management.ManagementFactory
import org.apache.hadoop.fs.Path
import org.apache.spark.scheduler.{SparkListener, SparkListenerTaskEnd, SparkListenerExecutorRemoved}

/** 只采集数值，独立于封存结果。任务结束时的执行器峰值来自 Spark 的周期采样。 */
private[batch] final class StageMetrics extends SparkListener {
  private val begin = System.nanoTime()
  private var tasks, retries, lost, input, output, read, written, spill, gc, execution, heap, cpu = 0L

  override def onTaskEnd(e: SparkListenerTaskEnd): Unit = synchronized {
    tasks += 1
    if (e.taskInfo.attemptNumber > 0) retries += 1
    val m = e.taskMetrics
    if (m != null) {
      input += m.inputMetrics.bytesRead
      output += m.outputMetrics.bytesWritten
      read += m.shuffleReadMetrics.totalBytesRead
      written += m.shuffleWriteMetrics.bytesWritten
      spill += m.diskBytesSpilled
      gc += m.jvmGCTime
      cpu += m.executorCpuTime
      execution = math.max(execution,m.peakExecutionMemory)
    }
    if (e.taskExecutorMetrics != null)
      heap = math.max(heap,e.taskExecutorMetrics.getMetricValue("JVMHeapMemory"))
  }

  override def onExecutorRemoved(e: SparkListenerExecutorRemoved): Unit = synchronized { lost += 1 }

  def write(repo: Repository, attempt: String, phase: String): Unit = synchronized {
    val driver = ManagementFactory.getMemoryMXBean.getHeapMemoryUsage.getUsed
    val report = Main.json.createObjectNode().put("phase",phase)
      .put("elapsed_ms",(System.nanoTime()-begin)/1000000L)
      .put("tasks",tasks).put("retries",retries).put("lost",lost).put("input_bytes",input)
      .put("output_bytes",output).put("shuffle_read",read).put("shuffle_write",written)
      .put("disk_spilled",spill).put("gc_ms",gc).put("cpu_ms",cpu/1000000L)
      .put("task_peak_execution",execution).put("executor_peak_heap",heap).put("driver_end_heap",driver)
    repo.write(new Path(repo.root,"measure_"+attempt+".json"),report)
  }
}
