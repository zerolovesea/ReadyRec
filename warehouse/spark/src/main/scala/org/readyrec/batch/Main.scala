package org.readyrec.batch

import java.io.{File, FileInputStream, InputStream}
import java.security.MessageDigest
import java.time.OffsetDateTime
import com.fasterxml.jackson.core.JsonParser
import com.fasterxml.jackson.databind.{DeserializationFeature, JsonNode, ObjectMapper}
import org.apache.hadoop.fs.{FileSystem, Path}
import org.apache.spark.sql.SparkSession
import scala.collection.JavaConverters._

/** 单次尝试的入口。物理目录来自部署配置，只接受封套逻辑引用和内容摘要。 */
object Main {
  private[batch] val json = new ObjectMapper().enable(JsonParser.Feature.STRICT_DUPLICATE_DETECTION)
    .enable(DeserializationFeature.FAIL_ON_TRAILING_TOKENS)

  private[batch] def sha(data: Array[Byte]): String =
    MessageDigest.getInstance("SHA-256").digest(data).map("%02x".format(_)).mkString

  private[batch] def streamDigest(in: InputStream): String = {
    val h = MessageDigest.getInstance("SHA-256")
    val bytes = new Array[Byte](65536)
    try {
      Iterator.continually(in.read(bytes)).takeWhile(_ >= 0).foreach(n => h.update(bytes, 0, n))
      h.digest().map("%02x".format(_)).mkString
    } finally in.close()
  }

  private[batch] def id(s: String): String = {
    require(s.matches("[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}"), "invalid reference")
    s
  }

  /** 指纹不含尝试号、输出位置和本次补跑桶。只将时点转换为 UTC 微秒。 */
  def fingerprint(job: JsonNode): String = {
    val values = new java.util.TreeMap[String, Object]()
    Seq("owner", "owner_id", "phase", "goal", "mode", "scope").foreach { k =>
      values.put(k, id(job.path(k).asText("")))
    }
    Seq("format", "bucket_count").foreach { k =>
      require(job.path(k).isInt)
      values.put(k, Int.box(job.get(k).intValue))
    }
    job.fieldNames.asScala.filter(_.endsWith("_digest")).foreach { k =>
      val v = job.path(k).asText("")
      require(v.matches("[a-f0-9]{64}"))
      values.put(k, v)
    }
    val stamp = job.path("as_of").asText("")
    require(!stamp.matches(".*[.][0-9]{7,}.*"))
    val time = OffsetDateTime.parse(stamp).toInstant
    values.put("as_of_us", Long.box(Math.addExact(Math.multiplyExact(time.getEpochSecond, 1000000L), time.getNano / 1000L)))
    sha(json.writeValueAsBytes(values))
  }

  /** 只向本次独占的 output_ref 写完整结果及各桶子清单。错误由提交端核对终态。 */
  def main(args: Array[String]): Unit = {
    require(args.length == 4 && args(0) == "--job-ref" && args(2) == "--job-digest")
    val spark = SparkSession.builder().config("spark.sql.session.timeZone", "UTC").getOrCreate()
    try {
      val measure = if (spark.conf.get("spark.readyrec.measure","false").toBoolean) {
        val listener = new StageMetrics
        spark.sparkContext.addSparkListener(listener)
        Some(listener)
      } else None
      val root = new Path(spark.conf.get("spark.readyrec.root"))
      val fs = root.getFileSystem(spark.sparkContext.hadoopConfiguration)
      val repo = new Repository(fs, root)
      val ref = id(args(1))
      val job = repo.read(new Path(root, ref), args(3))
      val fp = fingerprint(job)
      val phase = job.path("phase").asText()
      val owner = Map("prepare" -> "dataset", "fit" -> "model", "predict" -> "build")
      require(job.path("owner").asText == owner(phase) && job.path("attempt_id").asText == ref)
      require(job.path("format").asInt == 1 && job.path("goal").asText == "next_unseen_study")
      require(Set("experiment", "production").contains(job.path("mode").asText("")) && job.path("scope").asText == "full")
      val required = Set("format", "attempt_id", "owner", "owner_id", "phase", "goal", "mode", "scope",
        "scope_digest", "as_of", "plan_ref", "plan_digest", "input_ref", "input_digest", "grant_digest",
        "feature_digest", "bucket_count", "buckets", "budget_ref", "budget_digest", "code_digest", "output_ref")
      val modelFields = if (phase == "predict") Set("model_ref", "model_digest") else Set.empty[String]
      require(job.fieldNames.asScala.toSet == required ++ modelFields)
      val jar = new File(getClass.getProtectionDomain.getCodeSource.getLocation.toURI)
      require(streamDigest(new FileInputStream(jar)) == job.get("code_digest").asText)
      val budget = repo.resolve(job, "budget")
      val n = job.get("bucket_count").asInt
      require(n >= 1 && n <= 65536 && n <= budget.path("max_buckets").asInt)
      val selected = job.get("buckets")
      val buckets = if (selected.isArray) {
        require(phase != "fit" && selected.size() > 0 && selected.size() <= n)
        val ids = selected.elements.asScala.map { b => require(b.isInt); b.asInt }.toVector
        require(ids == ids.sorted.distinct && ids.head >= 0 && ids.last < n)
        ids
      } else {
        require(selected.asText == "all")
        (0 until n).toVector
      }
      val plan = repo.resolve(job, "plan")
      val input = repo.resolve(job, "input")
      Seq("grant", "feature", "scope").foreach { key =>
        val ref = id(plan.path(key + "_ref").asText(""))
        require(streamDigest(fs.open(new Path(root, ref))) == job.path(key + "_digest").asText)
      }
      val output = new Path(root, id(job.path("output_ref").asText("")))
      require(!fs.exists(output) && fs.mkdirs(output))
      val writer = new PartWriter(repo, output, job, buckets, fp, id(plan.path("domain").asText("")))
      val course = new Course(spark, repo, job, plan, budget, writer)
      if (job.get("mode").asText == "production")
        new Production(spark, repo, job, plan, budget, writer, course).run(phase, input)
      else course.run(phase, input)
      measure.foreach(_.write(repo, ref, phase))
      writer.finish()
      println("READYREC_STAGE_OK " + phase + " " + fp)
    } finally spark.stop()
  }
}

private[batch] final class Repository(val fs: FileSystem, val root: Path) {
  import Main._

  def read(path: Path, digest: String): JsonNode = {
    val size = fs.getFileStatus(path).getLen
    require(size > 0 && size <= 16777216, "manifest budget")
    val in = fs.open(path)
    val raw = new Array[Byte](size.toInt)
    try in.readFully(raw) finally in.close()
    require(sha(raw) == digest, "reference mismatch")
    json.readTree(raw)
  }

  def resolve(job: JsonNode, key: String): JsonNode =
    read(new Path(root, id(job.path(key + "_ref").asText(""))), job.path(key + "_digest").asText(""))

  def write(path: Path, node: JsonNode): String = {
    val raw = json.writeValueAsBytes(node)
    val out = fs.create(path, false)
    try out.write(raw) finally out.close()
    sha(raw)
  }
}
