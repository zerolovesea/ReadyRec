package org.readyrec.batch

import java.time.Instant
import com.fasterxml.jackson.databind.JsonNode
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{DataFrame, SparkSession}
import org.apache.spark.sql.functions._
import org.apache.spark.sql.expressions.Window

/** 按封存的 home 计划训练和预测，授权和审批由提交端先核验，作业再核对封存输入和根摘要。 */
private[batch] final class Production(spark: SparkSession, repo: Repository, job: JsonNode, plan: JsonNode,
    budget: JsonNode, writer: PartWriter, course: Course) {
  import Main._
  private val at = Instant.parse(job.get("as_of").asText)
  private val cutoff = Instant.parse(plan.get("training_cutoff").asText)
  private def resource(k: String): JsonNode = repo.read(new Path(repo.root,id(plan.get(k+"_ref").asText)),job.get(k+"_digest").asText)
  private val grant = resource("grant")
  private val scope = resource("scope")
  private val until = Instant.parse(grant.get("valid_until").asText)
  private val limit = budget.path("max_rows").asLong
  private def sql(s: String): DataFrame = spark.sql(s)
  private val recall = course.recall
  private val strategy = Strategy.read(plan)
  private val features = json.readTree("""[{"name":"interests","op":"split_set","source":"subjects","column":"interest_tags","separator":","},
    {"name":"topics","op":"split_set","source":"catalog","column":"tags","separator":","},
    {"name":"user_study_7d","op":"count","source":"interactions","by":["user_id"],"action":"study","days":7},
    {"name":"learner_count_30d","op":"count_distinct","source":"interactions","by":["course_id"],"column":"user_id","action":"study","days":30},
    {"name":"study_history","op":"sequence","source":"interactions","by":["user_id","session_id"],"column":"course_id","time":"event_time"},
    {"name":"tag_similarity","op":"jaccard","inputs":["interests","topics"]}]""")
  require(plan.get("domain").asText == "course" && grant.get("domain").asText == "course" &&
    Set("public_replay","recommendation").contains(grant.get("purpose").asText) &&
    until.isAfter(at) && until.isAfter(Instant.now()), "grant")
  require(resource("feature") == features && scope.path("rows").isIntegralNumber &&
    scope.get("rows").asLong > 0 && scope.get("rows").asLong <= limit &&
    scope.path("subjects_digest").asText("").matches("[0-9a-f]{64}"), "feature or scope")

  def run(phase: String, ref: JsonNode): Unit = {
    require(if (phase == "predict") !at.isBefore(cutoff) else at == cutoff)
    require(phase != "prepare" || !plan.has("strategy"),"unexpected preparation strategy")
    if (phase == "prepare") new Historical(spark,repo,ref,scope,at,limit,writer).prepare()
    else {
      val data = new SealedStage(spark,repo,job,ref,"prepare",at)
      if (phase == "fit") fit(data)
      else predict(data,new SealedStage(spark,repo,job,repo.resolve(job,"model"),"fit",cutoff))
    }
    require(until.isAfter(Instant.now()), "expired grant")
  }

  // 无会话号时仅对同场景的无号正动作按三十分钟切分，窗口按事件号稳定裁决。
  private def positive(data: SealedStage): DataFrame = {
    val events = data.load("facts").filter("action IN ('study','complete')")
    val seq = Window.partitionBy(col("user_id"), col("session_id").isNull).orderBy("event_us","event_id")
    val seen = Window.partitionBy("user_id","session_id","course_id").orderBy("event_us","event_id")
    events.withColumn("gap", col("event_us") - lag(col("event_us"),1).over(seq))
      .withColumn("start",when(col("gap").isNull || col("gap") >= 1800000000L,col("event_us")))
      .withColumn("session_id",coalesce(col("session_id"),last("start",true).over(seq).cast("string")))
      .withColumn("rn",row_number().over(seen)).filter("rn=1")
      .select("user_id","session_id","course_id","event_us","event_id").cache()
  }

  private def fit(data: SealedStage): Unit = {
    val courses = data.load("features.item")
    val events = positive(data).join(courses.select("course_id"),Seq("course_id"),"left_semi").cache()
    val training = events.groupBy("user_id","course_id").agg(max(struct(col("event_us"),col("event_id"))).as("last_time")).cache()
    training.createOrReplaceTempView("training")
    val edges = if (strategy.cf > 0) {
      course.runSQL(recall.substring(recall.indexOf("CACHE TABLE units"),recall.indexOf("CREATE TEMP VIEW seeds")))
      sql("SELECT seed,item_id,sim FROM neighbors")
    } else sql("SELECT '' AS seed,'' AS item_id,0.0D AS sim WHERE false")
    writer.save("neighbors",edges,"seed","item_id")
    writer.save("popular",sql("SELECT course_id AS item_id, COUNT(*) AS n FROM training GROUP BY course_id"),"item_id")
    writer.save("content",courses.select("course_id","tags"),"course_id")
    val metadata = spark.range(1).select(lit("home").as("scene"),lit(cutoff.toString).as("cutoff"),
      lit(job.get("input_digest").asText).as("input_digest"),lit(job.get("feature_digest").asText).as("feature_digest"),
      lit(job.get("grant_digest").asText).as("grant_digest"))
    writer.save("transformer",metadata,"scene")
    val metrics = training.agg(count(lit(1)).as("pairs"),countDistinct("course_id").as("trained_items"))
      .withColumn("scene",lit("home")).withColumn("training_positives",lit(events.count()))
    writer.save("metrics",metrics,"scene")
  }

  private def predict(data: SealedStage, model: SealedStage): Unit = {
    require(Strategy.read(repo.resolve(model.envelope,"plan")) == strategy,"strategy drift")
    val meta = model.load("transformer").take(2)
    require(meta.length == 1 && meta.head.toSeq == Seq("home",cutoff.toString,model.envelope.get("input_digest").asText,
      job.get("feature_digest").asText,job.get("grant_digest").asText),"incompatible model")
    val people = data.load("features.user").cache()
    val targets = data.load("targets").filter("scene='home'").select("user_id").cache()
    require(targets.count() == scope.get("rows").asLong && targets.distinct().count() == targets.count() &&
      targets.except(people.select("user_id")).isEmpty && people.count()==targets.count())
    val courses = data.load("features.item").withColumn("category",
      when(col("category").isNull || length(col("category"))===0,concat(lit("I:"),col("course_id")))
        .otherwise(concat(lit("G:"),col("category")))).cache()
    val history = positive(data)
    val popular = model.load("popular").join(courses.filter("status='1'").selectExpr("course_id AS item_id"),Seq("item_id"),"left_semi")
    val maxSeen = history.groupBy("user_id").count().agg(coalesce(max("count"),lit(0L))).head().getLong(0)
    val hot = popular.orderBy(desc("n"),asc("item_id")).limit(Math.toIntExact(maxSeen + strategy.fallback)).cache()
    require(Math.multiplyExact(people.count(),hot.count()) <= budget.path("max_popular_pairs").asLong,"popular expansion")
    people.createOrReplaceTempView("people")
    courses.createOrReplaceTempView("courses")
    history.createOrReplaceTempView("positives")
    model.load("neighbors").createOrReplaceTempView("neighbors")
    hot.createOrReplaceTempView("popular")
    sql("CREATE TEMP VIEW targets AS SELECT user_id AS sample_id,user_id AS entity_key FROM people")
    sql(s"""CREATE TEMP VIEW seeds AS WITH ordered AS (
        SELECT *,struct(event_us,event_id) AS stamp,
          max(struct(event_us,event_id)) OVER(PARTITION BY user_id,session_id) AS last_time,
          row_number() OVER(PARTITION BY user_id,session_id ORDER BY event_us DESC,event_id DESC) AS pos
        FROM positives), recent AS (
        SELECT *,dense_rank() OVER(PARTITION BY user_id ORDER BY last_time DESC) AS session_no FROM ordered)
        SELECT user_id,course_id,row_number() OVER(PARTITION BY user_id ORDER BY max(stamp) DESC) AS r
        FROM recent WHERE pos<=${strategy.items} AND session_no<=${strategy.sessions} GROUP BY user_id,course_id""")
    val routes = recall.substring(recall.indexOf("CREATE TEMP VIEW cf_scores"),recall.indexOf("CREATE TEMP VIEW popular_scores"))
      .replace("SPLIT(interest_tags,',')","filter(transform(split(interest_tags,','),x -> trim(x)),x -> x <> '')")
      .replace("SPLIT(tags,',')","filter(transform(split(tags,','),x -> trim(x)),x -> x <> '')")
    course.runSQL(routes)
    sql("""CREATE TEMP VIEW popular_scores AS SELECT t.entity_key AS user_id,p.item_id,CAST(p.n AS DOUBLE) AS score
      FROM targets t CROSS JOIN popular p""")
    // 先做资格过滤再按路截断。未启用的通道不进入执行计划。
    val channels = Seq(("cf_scores","cf",strategy.cf),("interest_scores","interest",strategy.content),
      ("popular_scores","popular",strategy.fallback)).collect {
      case (view,route,n) if n>0 =>
        spark.table(view).withColumn("route",lit(route)).withColumn("route_limit",lit(n))
    }
    val order = Window.partitionBy("user_id","route").orderBy(desc("score"),asc("item_id"))
    val eligible = channels.reduce(_.unionByName(_))
      .join(courses.filter("status='1'").selectExpr("course_id AS item_id","category AS group_key"),Seq("item_id"))
      .join(history.selectExpr("user_id","course_id AS item_id"),Seq("user_id","item_id"),"left_anti")
      .withColumn("pos",row_number().over(order)).filter("pos<=route_limit")
      .selectExpr("user_id AS sample_id","item_id","group_key","route","pos").cache()
    val resolved = strategy.rank(spark,eligible).cache()
    resolved.createOrReplaceTempView("resolved_rows")
    val coverage = sql("""SELECT t.sample_id,count(r.item_id) AS n FROM targets t
      LEFT JOIN resolved_rows r ON t.sample_id=r.sample_id GROUP BY t.sample_id""")
      .join(history.selectExpr("user_id AS sample_id").distinct().withColumn("warm",lit(true)),Seq("sample_id"),"left")
      .withColumn("cold",col("warm").isNull).drop("warm")
      .withColumn("empty_reason",when(col("n")===0,lit("NO_ELIGIBLE_ITEMS"))).withColumn("scene",lit("home")).cache()
    require(coverage.count()==targets.count())
    writer.save("candidates",eligible.drop("group_key"),"sample_id","route","pos")
    writer.save("results",resolved.withColumn("scene",lit("home")),"sample_id","rank_no")
    writer.save("coverage",coverage,"sample_id")
    writer.metric("processed",coverage.count())
    writer.metric("cold",coverage.filter("cold").count())
    writer.metric("empty",coverage.filter("n=0").count())
    writer.metric("nonempty",coverage.filter("n>0").count())
    writer.metric("short",coverage.filter(col("n")>0 && col("n")<strategy.k).count())
  }
}
