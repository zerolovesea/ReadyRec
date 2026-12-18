package org.readyrec.batch

import java.time.Instant
import com.fasterxml.jackson.databind.JsonNode
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{DataFrame, SparkSession}
import scala.collection.JavaConverters._

/** 只打开封套指向的不可变文件。空角色仍要求逐桶的空清单，禁止扫描整个目录。 */
private[batch] final class SealedStage(spark: SparkSession, repo: Repository, job: JsonNode,
    ref: JsonNode, phase: String, at: Instant) {
  import Main._
  private val output = id(ref.path("output_ref").asText(""))
  private val attempt = id(ref.path("attempt_id").asText(""))
  private val dir = new Path(repo.root, output)
  val envelope = repo.read(new Path(repo.root, attempt), ref.path("envelope_digest").asText(""))
  private val result = repo.read(new Path(dir, "result.json"), ref.path("result_digest").asText(""))
  private val fp = fingerprint(envelope)
  private val n = job.get("bucket_count").asInt
  private val expected = if (phase == "prepare")
    Set("targets", "features.user", "features.item", "facts", "exclusions")
    else Set("metrics", "popular", "neighbors", "content", "transformer")
  require(envelope.path("attempt_id").asText == attempt && envelope.path("output_ref").asText == output &&
    envelope.path("mode").asText == "production" && envelope.path("phase").asText == phase &&
    envelope.path("owner").asText == (if (phase == "prepare") "dataset" else "model") &&
    Instant.parse(envelope.path("as_of").asText) == at && envelope.path("scope").asText == "full")
  Seq("format","bucket_count","goal","grant_digest","feature_digest","code_digest").foreach { k =>
    require(envelope.path(k) == job.path(k), "incompatible stage")
  }
  if (phase == "prepare") require(envelope.get("scope_digest") == job.get("scope_digest"))
  else require(ref.path("approval").asText == "approved" && ref.get("approved_digest") == ref.get("result_digest") &&
    envelope.path("buckets").asText == "all", "model approval")
  require(result.path("format").asInt == 1 && result.path("attempt_id").asText == attempt &&
    result.path("phase").asText == phase && result.path("fingerprint").asText == fp && ref.path("fingerprint").asText == fp)
  private val entries = result.path("roles").elements.asScala.toVector.groupBy(_.get("role").asText)
  require(entries.keySet == expected)
  private val paths = entries.map { case (role, buckets) =>
    require(buckets.map(_.get("bucket").asInt).sorted == (0 until n).toVector, "missing bucket")
    val files = buckets.flatMap { b =>
      val relative = role + "/bucket-" + b.get("bucket").asInt + "/files.json"
      require(b.get("relative_path").asText == relative)
      val list = new Path(dir, relative)
      val parts = repo.read(list, b.get("digest").asText)
      require(parts.isArray && parts.size <= 256)
      val fragments = parts.elements.asScala.toVector
      require(fragments.map(_.get("rows").asLong).sum == b.get("rows").asLong &&
        fragments.map(_.get("bytes").asLong).sum == b.get("bytes").asLong)
      fragments.map { f =>
        val name = id(f.get("name").asText)
        val path = new Path(list.getParent, name)
        require(name.endsWith(".parquet") && repo.fs.getFileStatus(path).getLen == f.get("bytes").asLong &&
          streamDigest(repo.fs.open(path)) == f.get("sha256").asText)
        val reader = org.apache.parquet.hadoop.ParquetFileReader.open(
          org.apache.parquet.hadoop.util.HadoopInputFile.fromPath(path, repo.fs.getConf))
        try require(reader.getRecordCount > 0 && reader.getRecordCount == f.get("rows").asLong) finally reader.close()
        path.toString
      }
    }
    require(files.distinct == files && buckets.map(_.get("rows").asLong).sum == result.get("counts").get(role).asLong)
    role -> files
  }

  def load(role: String): DataFrame = {
    val files = paths(role)
    if (files.nonEmpty) spark.read.parquet(files: _*)
    else {
      val ddl = role match {
        case "facts" => "user_id string,event_id string,session_id string,course_id string,scene string,action string,event_us bigint,available_us bigint"
        case "exclusions" => "user_id string,course_id string"
        case "neighbors" => "seed string,item_id string,sim double"
        case "popular" => "item_id string,n bigint"
        case _ => throw new IllegalArgumentException("missing required role")
      }
      spark.createDataFrame(new java.util.ArrayList[org.apache.spark.sql.Row](),
        org.apache.spark.sql.types.StructType.fromDDL(ddl))
    }
  }
}
