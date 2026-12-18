package readyrec

import org.apache.spark.sql.SparkSession

/** 在隔离目录核验公开数据上的标签召回和人数加权。只回传基数和有序摘要。 */
object Check {
  /** 参数是已标记的本次 HDFS 工作目录。输入最多 1682 个种子，每种子只验前五项。 */
  def main(args: Array[String]): Unit = {
    require(args.length == 1 && args(0).matches("readyrec-[a-f0-9]{32}"))
    val root = args(0)
    val spark = SparkSession.builder().getOrCreate()
    try {
      require(spark.version == "3.3.0" && spark.sparkContext.master == "yarn")
      val catalog = spark.read.option("header", "true").csv(root + "/catalog.csv")
      catalog.createOrReplaceTempView("catalog")
      val counts = spark.sql("""
        SELECT COUNT(*), COUNT(DISTINCT id), SUM(CAST(votes AS BIGINT)) FROM catalog
      """).head()
      require(counts.getLong(0) == 1682 && counts.getLong(1) == 1682 && counts.getLong(2) == 100000)
      // 标签集合在投影时去重。以共同标签连接，再按有向物品对计数。
      val result = spark.sql("""
        WITH terms AS (
          SELECT id, CAST(votes AS DOUBLE) AS votes, SIZE(SPLIT(genres,'[|]')) AS n,
                 EXPLODE(SPLIT(genres,'[|]')) AS term
          FROM catalog WHERE genres IS NOT NULL AND genres <> ''
        ), pairs AS (
          SELECT a.id AS seed, b.id AS item, MAX(b.votes) AS votes,
                 COUNT(*) / CAST(MAX(a.n + b.n) - COUNT(*) AS DOUBLE) AS sim
          FROM terms a JOIN terms b ON a.term=b.term AND a.id<>b.id
          GROUP BY a.id, b.id
        ), ranked AS (
          SELECT seed, item, ROW_NUMBER() OVER (
            PARTITION BY seed ORDER BY (sim + votes / 600.0D) / 2.0D DESC, sim DESC, item
          ) AS pos FROM pairs
        )
        SELECT c.id, COALESCE(r.pos,0) AS pos, COALESCE(r.item,'-') AS item
        FROM catalog c LEFT JOIN ranked r ON c.id=r.seed AND r.pos<=5
      """)
      result.write.mode("errorifexists").parquet(root + "/result")
      spark.read.parquet(root + "/result").createOrReplaceTempView("saved")
      // 数据集固定且最多 8410 项，聚合只为比较完整顺序，不用于无界生产名单。
      val check = spark.sql("""
        SELECT COUNT(DISTINCT id), COUNT(*), SUM(IF(pos=0,1,0)),
               SHA2(CONCAT_WS(',',SORT_ARRAY(COLLECT_LIST(CONCAT_WS(':',id,CAST(pos AS STRING),item)))),256)
        FROM saved
      """).head()
      require(check.getLong(0) == 1682)
      println("READYREC_OK " + spark.sparkContext.applicationId + " " + check.toSeq.mkString(" "))
    } finally {
      spark.stop()
    }
  }
}
