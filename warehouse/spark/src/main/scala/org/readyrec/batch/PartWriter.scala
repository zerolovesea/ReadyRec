package org.readyrec.batch

import java.nio.ByteBuffer
import java.nio.charset.StandardCharsets.UTF_8
import java.security.MessageDigest
import com.fasterxml.jackson.databind.JsonNode
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.DataFrame
import org.apache.spark.sql.functions._

private[batch] object StableBucket {
  // 非空 UTF-8 键按域、主体粒度、键依次编码。返回非负 Int，与 Go 的无符号取余一致。
  def apply(domain: String, key: String, count: Int): Int = {
    require(key != null && key.nonEmpty)
    val h = MessageDigest.getInstance("SHA-256")
    Seq(domain, "subject", key).foreach { v =>
      val bytes = v.getBytes(UTF_8)
      h.update(ByteBuffer.allocate(4).putInt(bytes.length).array())
      h.update(bytes)
    }
    java.lang.Long.remainderUnsigned(ByteBuffer.wrap(h.digest()).getLong, count.toLong).toInt
  }
}

private[batch] final class PartWriter(repo: Repository, dest: Path, job: JsonNode,
    buckets: Vector[Int], fingerprint: String, domain: String) {
  import Main._
  private val fs = repo.fs
  private val result = json.createObjectNode()
  private val roles = result.putArray("roles")
  private val counts = result.putObject("counts")

  def metric(name: String, value: Long): Unit = {
    require(value >= 0L && !counts.has(name))
    counts.put(name, value)
  }

  /** 按逻辑桶写入。只在 Driver 接收有上限的文件统计，每桶仅封存一个有序 Parquet。 */
  def save(role: String, frame: DataFrame, key: String, order: String*): Unit = {
    val n = job.get("bucket_count").asInt
    val boundDomain = domain
    val assign = udf((s: String) => StableBucket(boundDomain, s, n))
    val base = new Path(dest, id(role))
    val parts = frame.withColumn("rr_bucket", assign(col(key)))
      .filter(col("rr_bucket").isin(buckets.map(Int.box): _*))
      .repartition(col("rr_bucket"))
      .sortWithinPartitions((Seq("rr_bucket", key) ++ order).map(col): _*)
    parts.write.partitionBy("rr_bucket").parquet(base.toString)
    var total = 0L
    buckets.foreach { bucket =>
      val name = role + "/bucket-" + bucket
      val staging = new Path(base, "rr_bucket=" + bucket)
      val dir = new Path(dest, name)
      if (fs.exists(staging)) require(fs.rename(staging, dir)) else require(fs.mkdirs(dir))
      val files = fs.listStatus(dir).filter(_.getPath.getName.endsWith(".parquet"))
      val entries = json.createArrayNode()
      var rows, bytes = 0L
      files.sortBy(_.getPath.getName).foreach { f =>
        val footer = org.apache.parquet.hadoop.ParquetFileReader.open(
          org.apache.parquet.hadoop.util.HadoopInputFile.fromPath(f.getPath, fs.getConf))
        val size = try footer.getRecordCount finally footer.close()
        if (size > 0) {
          rows += size
          bytes += f.getLen
          entries.addObject().put("name", f.getPath.getName).put("rows", size).put("bytes", f.getLen)
            .put("sha256", streamDigest(fs.open(f.getPath)))
        }
      }
      total += rows
      val digest = repo.write(new Path(dir, "files.json"), entries)
      roles.addObject().put("role", role).put("bucket", bucket).put("relative_path", name + "/files.json")
        .put("rows", rows).put("bytes", bytes).put("digest", digest)
    }
    counts.put(role, total)
  }

  def finish(): Unit = {
    repo.write(new Path(dest, "metrics.json"), counts)
    result.put("format", 1).put("attempt_id", job.get("attempt_id").asText)
      .put("phase", job.get("phase").asText).put("fingerprint", fingerprint).put("metrics_ref", "metrics.json")
    repo.write(new Path(dest, "result.json"), result)
  }
}
