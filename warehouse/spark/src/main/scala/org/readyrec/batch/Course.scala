package org.readyrec.batch

import java.time.OffsetDateTime
import com.fasterxml.jackson.databind.JsonNode
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{DataFrame, SparkSession}
import org.apache.spark.sql.functions._
import scala.collection.JavaConverters._
import scala.io.Source

/** 稳定主体、静态课程和即时可见行为的实验执行器。共享审核过的 ItemCF 及融合 SQL。 */
private[batch] final class Course(spark: SparkSession, repo: Repository, job: JsonNode,
    plan: JsonNode, budget: JsonNode, writer: PartWriter) {
  import Main._

  private def sql(s: String): DataFrame = spark.sql(s)
  private def source(name: String): String = {
    val text = Source.fromInputStream(getClass.getResourceAsStream("/" + name), "UTF-8")
    try text.getLines().filterNot(_.trim.startsWith("--")).mkString("\n") finally text.close()
  }
  val recall = source("recall.sql")
  val ranking = source("batch.sql")
  def runSQL(script: String): Unit =
    script.split(";").map(_.trim).filter(_.nonEmpty).foreach(sql)

  private val asOf = OffsetDateTime.parse(job.path("as_of").asText).toInstant
  private val cutoff = OffsetDateTime.parse(plan.path("training_cutoff").asText).toInstant
  private val limit = budget.path("max_rows").asLong
  require(plan.path("template").asText == "course_home_v1" && !asOf.isBefore(cutoff) && limit > 0)
  require(plan.path("as_of").asText == job.path("as_of").asText)

  def run(phase: String, input: JsonNode): Unit = phase match {
    case "prepare" => prepare(input)
    case "fit" => fit(input)
    case "predict" => predict(input, repo.resolve(job, "model"))
  }

  private def inputTable(input: JsonNode, name: String, key: String): DataFrame = {
    val ref = input.get(name)
    val file = new Path(repo.root, id(ref.path("ref").asText("")))
    require(streamDigest(repo.fs.open(file)) == ref.path("sha256").asText)
    val table = spark.read.option("header", "true").option("mode", "FAILFAST").csv(file.toString)
    val stats = table.agg(count(lit(1)), countDistinct(col(key)), min(length(trim(col(key))))).head()
    require(stats.getLong(0) > 0 && stats.getLong(0) <= limit && stats.getLong(0) == stats.getLong(1) &&
      stats.getInt(2) > 0, "invalid primary key or budget")
    table
  }

  // 上游角色按文件清单枚举，不以目录通配符接受未声明分片或越界路径。
  private def load(input: JsonNode, role: String, phase: String): DataFrame = {
    val dir = new Path(repo.root, id(input.path("output_ref").asText("")))
    val meta = repo.read(new Path(dir, "result.json"), input.path("result_digest").asText(""))
    require(meta.path("phase").asText == phase && meta.path("fingerprint").asText == input.path("fingerprint").asText)
    val entries = meta.get("roles").elements.asScala.filter(_.path("role").asText == role).toVector
    require(entries.map(_.get("bucket").asInt).sorted == (0 until job.get("bucket_count").asInt).toVector)
    val files = entries.flatMap { b =>
      val bucket = b.get("bucket").asInt
      val relative = role + "/bucket-" + bucket + "/files.json"
      require(relative == b.get("relative_path").asText)
      val list = new Path(dir, relative)
      val parts = repo.read(list, b.get("digest").asText)
      require(parts.isArray && parts.size() <= 256)
      parts.elements.asScala.map { f =>
        val path = new Path(list.getParent, id(f.get("name").asText))
        require(repo.fs.getFileStatus(path).getLen == f.get("bytes").asLong &&
          streamDigest(repo.fs.open(path)) == f.get("sha256").asText)
        path.toString
      }
    }
    require(files.nonEmpty && files.distinct.size == files.size)
    spark.read.parquet(files: _*)
  }

  private def prepare(input: JsonNode): Unit = {
    val people = inputTable(input, "subjects", "user_id").select("user_id", "interest_tags")
    val courses = inputTable(input, "catalog", "course_id").select("course_id", "tags", "category", "status")
    val events = inputTable(input, "interactions", "event_id").select("event_id", "user_id", "session_id",
      "course_id", "behavior", "scene", "event_time").withColumn("at_time", col("event_time").cast("timestamp"))
    require(courses.where("status IS NULL OR status NOT IN ('0','1')").limit(1).count() == 0)
    require(events.where("at_time IS NULL OR session_id IS NULL").limit(1).count() == 0)
    val facts = events.filter(col("scene") === "home" && col("behavior").isin("study", "complete") &&
      col("at_time") < lit(java.sql.Timestamp.from(asOf)) &&
      col("at_time") >= lit(java.sql.Timestamp.from(asOf.minusSeconds(90L * 86400L))))
      .join(people.select("user_id"), Seq("user_id"), "left_semi")
      .join(courses.select("course_id"), Seq("course_id"), "left_semi")
      .groupBy("user_id", "session_id", "course_id").agg(min("at_time").as("at_time")).cache()
    writer.save("targets", people.select("user_id"), "user_id")
    writer.save("features.user", people, "user_id")
    writer.save("features.item", courses, "course_id")
    writer.save("facts", facts.selectExpr("user_id", "session_id", "course_id", "unix_micros(at_time) AS event_us"),
      "user_id", "event_us", "course_id")
    writer.save("exclusions", facts.select("user_id", "course_id").distinct(), "user_id", "course_id")
  }

  private def history(input: JsonNode): DataFrame =
    load(input, "facts", "prepare").selectExpr("user_id", "session_id", "course_id", "timestamp_micros(event_us) AS at_time")

  private def fit(input: JsonNode): Unit = {
    val positive = history(input).filter(col("at_time") < lit(java.sql.Timestamp.from(cutoff)))
    val training = positive.groupBy("user_id", "course_id").agg(max("at_time").as("last_time")).cache()
    training.createOrReplaceTempView("training")
    runSQL(recall.substring(recall.indexOf("CACHE TABLE units"), recall.indexOf("CREATE TEMP VIEW seeds")))
    val neighbors = sql("SELECT seed,item_id,sim FROM neighbors")
    val popular = sql("SELECT course_id AS item_id, COUNT(*) AS n FROM training GROUP BY course_id")
    writer.save("neighbors", neighbors, "seed", "item_id")
    writer.save("popular", popular, "item_id")
    writer.save("content", load(input, "features.item", "prepare").select("course_id", "tags"), "course_id")
    writer.save("transformer", spark.range(1).select(lit("home").as("scene"), lit(cutoff.toString).as("cutoff")), "scene")
    writer.save("metrics", training.agg(count(lit(1)).as("pairs")).withColumn("scene", lit("home")), "scene")
  }

  private def predict(input: JsonNode, model: JsonNode): Unit = {
    val people = load(input, "features.user", "prepare")
    val courses = load(input, "features.item", "prepare")
    val popular = load(model, "popular", "fit")
    val metadata = load(model, "transformer", "fit").limit(2).collect()
    require(metadata.length == 1 && metadata.head.getString(1) == cutoff.toString)
    require(Math.multiplyExact(people.count(), popular.count()) <= budget.path("max_popular_pairs").asLong,
      "popular expansion exceeds budget")
    people.createOrReplaceTempView("people")
    courses.createOrReplaceTempView("courses")
    history(input).createOrReplaceTempView("positives")
    load(model, "neighbors", "fit").createOrReplaceTempView("neighbors")
    popular.createOrReplaceTempView("popular")
    sql("CREATE TEMP VIEW targets AS SELECT user_id AS sample_id, user_id AS entity_key FROM people")
    runSQL(recall.substring(recall.indexOf("CREATE TEMP VIEW seeds"), recall.indexOf("CREATE TEMP VIEW popular_scores")))
    sql("""CREATE TEMP VIEW popular_scores AS
      SELECT t.entity_key AS user_id, p.item_id, CAST(p.n AS DOUBLE) AS score FROM targets t CROSS JOIN popular p""")
    runSQL(recall.substring(recall.indexOf("CACHE TABLE eligible_routes")))
    val resolved = sql(ranking.substring(ranking.indexOf("WITH ranked AS"), ranking.indexOf(";", ranking.indexOf("WITH ranked AS")))).cache()
    resolved.createOrReplaceTempView("resolved_rows")
    val coverage = sql(ranking.substring(ranking.indexOf("SELECT t.sample_id,count"))).cache()
    require(coverage.count() == people.count())
    writer.save("candidates", sql("SELECT sample_id,item_id,route,pos FROM eligible_routes WHERE pos<=100"),
      "sample_id", "route", "pos")
    writer.save("results", resolved.withColumn("scene", lit("home")), "sample_id", "rank_no")
    writer.save("coverage", coverage.withColumn("scene", lit("home")), "sample_id")
  }
}
