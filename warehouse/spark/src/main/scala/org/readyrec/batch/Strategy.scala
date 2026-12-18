package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import org.apache.spark.sql.{DataFrame, SparkSession}
import scala.collection.JavaConverters._

/** 封存的执行参数。只接受内置路由和有界整数，浏览器不能传入 SQL 或表达式。 */
private[batch] final case class Strategy(k: Int, sessions: Int, items: Int, maxGroup: Int,
    pool: Int, cf: Int, content: Int, fallback: Int) {

  /** 主路先按 RRF 缩池。热门路只补位，最后统一做组限和连续排名。 */
  def rank(spark: SparkSession, eligible: DataFrame): DataFrame = {
    eligible.createOrReplaceTempView("eligible")
    // 仅热门时主路和补位同序，无须展开两次，也不需要融合。
    if (cf == 0 && content == 0) {
      spark.sql("""CREATE TEMP VIEW pooled_items AS
        SELECT sample_id,item_id,group_key,0 AS tier,pos,'POPULAR' AS reason FROM eligible""")
    } else {
      spark.sql(s"""CREATE TEMP VIEW pooled_items AS
        WITH positions AS (
          SELECT sample_id,item_id,group_key,
            max(if(route='cf',pos,null)) AS cf_rank,
            max(if(route='interest',pos,null)) AS interest_rank,
            max(if(route='popular',pos,null)) AS pop_rank
          FROM eligible GROUP BY sample_id,item_id,group_key
        ), scored AS (
          SELECT *,coalesce(1.0D/(60+cf_rank),0.0D)+coalesce(1.0D/(60+interest_rank),0.0D) AS rrf,
            least(cf_rank,interest_rank) AS best,
            CASE WHEN cf_rank IS NULL AND interest_rank IS NULL THEN 'POPULAR'
                 WHEN cf_rank IS NULL OR interest_rank<cf_rank THEN 'INTEREST_MATCH'
                 ELSE 'ITEM_CF' END AS reason FROM positions
        ), ordered AS (
          SELECT *,row_number() OVER (PARTITION BY sample_id ORDER BY rrf DESC,best,item_id) AS seq
          FROM scored
        )
        SELECT sample_id,item_id,group_key,if(seq<=$pool AND best IS NOT NULL,0,1) AS tier,
          if(seq<=$pool AND best IS NOT NULL,seq,pop_rank) AS pos,reason
        FROM ordered WHERE (seq<=$pool AND best IS NOT NULL) OR pop_rank IS NOT NULL""")
    }
    spark.sql(s"""WITH grouped AS (
         SELECT *,row_number() OVER (PARTITION BY sample_id,group_key ORDER BY tier,pos,item_id) AS in_group
         FROM pooled_items
       ), final AS (
         SELECT sample_id,item_id,reason,row_number() OVER (PARTITION BY sample_id ORDER BY tier,pos,item_id) AS rank_no
         FROM grouped WHERE in_group<=$maxGroup
       )
       SELECT sample_id,item_id,reason,rank_no FROM final WHERE rank_no<=$k""")
  }
}

private[batch] object Strategy {
  val default = Strategy(20,5,20,5,100,100,50,30)
  def read(plan: JsonNode): Strategy = {
    if (!plan.has("strategy")) return default
    val s = plan.get("strategy")
    require(s.isObject && s.fieldNames.asScala.toSet == Set("algorithm","top_k","max_sessions","max_items",
      "max_per_group","pool_size","cf_limit","content_limit","fallback_limit"), "strategy fields")
    def number(key: String, min: Int, max: Int): Int = {
      val v = s.get(key)
      require(v.isInt && v.intValue >= min && v.intValue <= max,"strategy bounds")
      v.intValue
    }
    val k = number("top_k",1,20)
    val cf = number("cf_limit",0,100)
    val content = number("content_limit",0,50)
    val alg = (cf>0,content>0) match {
      case (true,true) => "hybrid"
      case (true,false) => "item_cf"
      case (false,true) => "content"
      case _ => "popular"
    }
    require(s.path("algorithm").asText == alg,"route limits")
    Strategy(k,number("max_sessions",1,5),number("max_items",1,20),number("max_per_group",1,20),
      number("pool_size",k,100),cf,content,number("fallback_limit",1,30))
  }
}
