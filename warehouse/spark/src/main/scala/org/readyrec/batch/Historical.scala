package org.readyrec.batch

import java.time.Instant
import com.fasterxml.jackson.databind.JsonNode
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{Column, DataFrame, SparkSession}
import org.apache.spark.sql.expressions.Window
import org.apache.spark.sql.functions._
import scala.collection.JavaConverters._

/** 只接受稳定主体的固定课程投影。先按可知时间重放修订，再判定有效区间。 */
private[batch] final class Historical(spark: SparkSession, repo: Repository, input: JsonNode, scope: JsonNode,
    at: Instant, limit: Long, writer: PartWriter) {
  import Main._
  private val cutoff = lit(java.sql.Timestamp.from(at))
  private def before(days: Int): Column = lit(java.sql.Timestamp.from(at.minusSeconds(days * 86400L)))
  private val stamp = "^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}([.][0-9]{1,6})?(Z|[+-][0-9]{2}:[0-9]{2})$"
  private def invalid(k: String): Column = col(k).isNull || length(trim(col(k))) === 0 || length(col(k)) > 128
  private def badTime(k: String): Column =
    col(k).isNull || !col(k).rlike(stamp) || col(k).cast("timestamp").isNull

  private def csv(role: String, columns: String*): DataFrame = {
    val ref = input.path(role)
    require(ref.path("rows").isIntegralNumber && ref.get("rows").asLong <= limit && ref.get("rows").asLong >= 0)
    val complete = Instant.parse(ref.path("complete_through").asText)
    val received = Instant.parse(ref.path("received_at").asText)
    require(!Instant.parse(ref.path("from").asText).isAfter(at.minusSeconds(90L * 86400L)) &&
      !complete.isBefore(at) && !received.isBefore(complete) && !received.isAfter(at), "watermark")
    val file = new Path(repo.root, id(ref.path("ref").asText("")))
    require(streamDigest(repo.fs.open(file)) == ref.path("sha256").asText)
    val frame = spark.read.option("header", "true").option("mode", "FAILFAST")
      .option("escape", "\"").option("maxCharsPerColumn", "4096").csv(file.toString)
    require(columns.forall(frame.columns.contains))
    val data = frame.select(columns.map(col): _*).cache()
    require(data.count() == ref.get("rows").asLong, "row count")
    data
  }

  private def dimension(role: String, key: String, fields: Seq[String]): DataFrame = {
    val names = key +: fields
    val current = csv(role, names: _*)
    val historyName = if (role == "subjects") "subject_history" else "catalog_history"
    val rows = csv(historyName, (names ++ Seq("effective", "until", "published", "revision")): _*)
    require(current.filter(invalid(key)).isEmpty && current.select(key).distinct().count() == input.get(role).get("rows").asLong)
    if (role == "catalog") require(current.filter("status IS NULL OR status NOT IN ('0','1')").isEmpty)
    val timed = rows.withColumn("since", col("effective").cast("timestamp"))
      .withColumn("end", col("until").cast("timestamp"))
      .withColumn("known", col("published").cast("timestamp"))
      .withColumn("rev", col("revision").cast("long"))
    require(timed.filter(invalid(key) || badTime("effective") || badTime("published") ||
      (col("until").isNotNull && (badTime("until") || col("end") < col("since"))) ||
      col("rev").isNull || !col("revision").rlike("^[0-9]+$")).isEmpty, "invalid history")
    val unique = timed.distinct()
    require(unique.groupBy(key, "since", "rev").count().filter("count > 1").isEmpty, "conflicting revision")
    val w = Window.partitionBy(key, "since").orderBy(desc("rev"))
    val visible = unique.filter(col("known") <= cutoff && col("since") <= cutoff)
      .withColumn("rn", row_number().over(w))
      .filter(col("rn") === 1 && (col("end").isNull || col("end") > cutoff))
      .select(names.map(col): _*).cache()
    require(visible.groupBy(key).count().filter("count > 1").isEmpty, "overlapping history")
    // 两侧已经验证主键唯一。使用集合差避免 Spark 3.3 在 isEmpty 下裁掉生成器的键列。
    require(current.except(visible).isEmpty, "history does not prove snapshot")
    if (role == "catalog") require(visible.except(current).isEmpty, "incomplete catalog")
    rows.unpersist()
    visible.unpersist()
    current
  }

  def prepare(): Unit = {
    require(input.fieldNames.asScala.toSet == Set("subjects","catalog","interactions","subject_history","catalog_history"))
    require(input.get("subjects").get("sha256") == scope.get("subjects_digest") &&
      input.get("subjects").get("rows") == scope.get("rows") && input.get("catalog").path("rows").asLong > 0)
    val people = dimension("subjects", "user_id", Seq("interest_tags"))
    val courses = dimension("catalog", "course_id", Seq("tags", "category", "status"))
    val raw = csv("interactions", "event_id","user_id","course_id","session_id","scene","behavior","event_time","arrived_at")
    val unique = raw.distinct().withColumn("at_time", col("event_time").cast("timestamp"))
      .withColumn("known", col("arrived_at").cast("timestamp")).cache()
    require(unique.filter(Seq("event_id","user_id","course_id","scene","behavior").map(invalid).reduce(_ || _) ||
      badTime("event_time") || badTime("arrived_at") || col("known") < col("at_time")).isEmpty, "invalid event")
    require(unique.groupBy("event_id").count().filter("count > 1").isEmpty, "conflicting event")
    writer.metric("duplicates", input.get("interactions").get("rows").asLong - unique.count())
    val events = unique.filter(col("scene") === "home" && col("known") <= cutoff &&
      col("at_time") >= before(90) && col("at_time") < cutoff)
      .join(people.select("user_id"), Seq("user_id"), "left_semi")
      .selectExpr("user_id","event_id","session_id","course_id","scene","behavior AS action",
        "unix_micros(at_time) AS event_us","unix_micros(known) AS available_us").cache()
    val study = events.filter("action = 'study'")
    val learned = study.filter(expr("timestamp_micros(event_us)") >= before(7)).groupBy("user_id")
      .agg(count(lit(1)).as("user_study_7d"))
    val learners = study.filter(expr("timestamp_micros(event_us)") >= before(30)).groupBy("course_id")
      .agg(countDistinct("user_id").as("learner_count_30d"))
    writer.save("targets", people.select("user_id").withColumn("scene", lit("home")), "user_id")
    writer.save("features.user", people.join(learned, Seq("user_id"), "left").na.fill(0L), "user_id")
    writer.save("features.item", courses.join(learners, Seq("course_id"), "left").na.fill(0L), "course_id")
    writer.save("facts", events, "user_id", "event_us", "event_id")
    writer.save("exclusions", events.filter("action IN ('study','complete')").select("user_id","course_id")
      .distinct(), "user_id", "course_id")
  }
}
