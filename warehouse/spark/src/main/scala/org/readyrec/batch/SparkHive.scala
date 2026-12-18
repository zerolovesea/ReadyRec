package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import com.fasterxml.jackson.databind.node.ObjectNode
import java.nio.charset.StandardCharsets
import java.nio.file.{Files, Paths, StandardOpenOption}
import java.sql.Timestamp
import java.time.{Instant, LocalDate}
import java.util.UUID
import org.apache.hadoop.fs.{FileContext, FileSystem, Options, Path}
import org.apache.hadoop.hive.conf.HiveConf
import org.apache.parquet.hadoop.ParquetFileReader
import org.apache.parquet.hadoop.util.HadoopInputFile
import org.apache.parquet.schema.{LogicalTypeAnnotation, Type}
import org.apache.parquet.schema.PrimitiveType.PrimitiveTypeName.{BINARY, INT32, INT64}
import org.apache.spark.sql.{DataFrame, SparkSession}
import org.apache.spark.sql.functions._
import scala.collection.JavaConverters._
import scala.util.control.NonFatal

/** 提交端以 client 模式访问部署方登记的 Hive 外部表。请求和有限的结果都留在私有临时目录。 */
object SparkHive {
  import Main.json

  private def rejected(err: Throwable): ObjectNode = {
    err.printStackTrace(System.err)
    json.createObjectNode().put("status", "rejected")
  }

  def main(args: Array[String]): Unit = {
    require(args.length == 2)
    val input = Paths.get(args(0))
    val output = Paths.get(args(1))
    require(input.isAbsolute && output.isAbsolute && input.getParent == output.getParent &&
      Files.size(input) <= 65536 && !Files.exists(output))
    val request = json.readTree(Files.readAllBytes(input))
    def save(result: ObjectNode): Unit = {
      val bytes = json.writeValueAsBytes(result)
      require(bytes.length <= 65536)
      Files.write(output, bytes, StandardOpenOption.CREATE_NEW)
    }
    var session = Option.empty[SparkSession]
    try {
      val worker = try {
        val spark = SparkSession.builder().config("spark.sql.session.timeZone", "UTC")
          // Spark 3.3 的向量化读取器无法读取 Go 封存分片中的 DELTA_LENGTH_BYTE_ARRAY。
          // 保留原始 Parquet 字节和摘要，只在本次落表与回查会话启用逐行读取。
          .config("spark.sql.parquet.enableVectorizedReader", "false")
          .enableHiveSupport().getOrCreate()
        session = Some(spark)
        new SparkHive(spark, request)
      } catch {
        case NonFatal(err) if request.path("action").asText == "commit" =>
          save(rejected(err))
          return
      }
      // 开始执行后不可用初始化失败的处理逻辑，尤其不能把丢失的 ALTER 应答当成拒绝。
      save(worker.run())
    } finally session.foreach(_.stop())
  }
}

private[batch] final class SparkHive(spark: SparkSession, request: JsonNode) {
  import Main.{json, sha, streamDigest}

  private def field(key: String) = request.path(key).asText("")
  private def names(key: String, size: Int): Vector[String] = {
    val values = request.path(key)
    require(values.isArray && values.size() == size)
    values.elements.asScala.map(_.asText("")).toVector
  }
  private def quoted(name: String) = "`" + name + "`"

  private val action = field("action")
  private val table = field("table").split("[.]", -1).toVector
  private val columns = names("columns", 7)
  private val partitions = names("partitions", 3)
  private val all = columns ++ partitions
  require(table.length == 2 && all.distinct == all &&
    (table ++ all).forall(_.matches("[a-z][a-z0-9_]{0,63}")))
  private val target = table.map(quoted).mkString(".")
  private val batch = request.path("batch")
  private val spec = batch.path("spec")
  private val id = batch.path("delivery_id").asText("")
  private val scene = spec.path("scene").asText("")
  private val date = LocalDate.parse(spec.path("business_date").asText(""))
  private val day = field("date_format") match {
    case "yyyyMMdd" => date.toString.replace("-", "")
    case "yyyy-MM-dd" => date.toString
    case _ => throw new IllegalArgumentException("date format")
  }
  private val until = batch.path("valid_until").asText("")
  private val expiry = Instant.parse(until)
  private val rows = batch.path("row_count").asLong(-1)
  private val keys = batch.path("keys").asLong(-1)
  private val empty = batch.path("empty").asLong(-1)
  private val k = spec.path("top_k").asInt(-1)
  private val marker = field("marker")
  require(Set("prepare", "commit", "lookup", "preview").contains(action))
  require(!spec.has("hive_date_format") || spec.path("hive_date_format").asText == field("date_format"))
  require(id.matches("delivery_[0-9a-f]{64}") && marker.matches("[0-9a-f]{64}") &&
    date.toString.matches("[0-9]{4}-[0-9]{2}-[0-9]{2}") && scene.matches("[a-z][a-z0-9_]{0,31}") &&
    spec.path("mode").asText == "append" && spec.path("by").asText == "subject" &&
    k > 0 && k <= 20 && rows > 0 && keys > empty && empty >= 0)
  private val mapping = partitions.zip(Vector(day, scene, id))
  private val predicates = mapping.map { case (name, value) => quoted(name) + "='" + value + "'" }
  private val partition = "PARTITION (" + predicates.mkString(", ") + ")"
  private val query = s"SELECT ${columns.map(quoted).mkString(", ")} FROM $target WHERE ${predicates.mkString(" AND ")}"

  private val conf = spark.sparkContext.hadoopConfiguration
  private val fs = FileSystem.get(conf)
  private val local = spark.sparkContext.isLocal && fs.getUri.getScheme == "file"
  private val root = {
    val uri = field("hdfs_uri")
    val path = if (local) {
      require(uri.startsWith("/") && uri.endsWith("/deliveries"))
      new Path(uri)
    } else {
      // 集群提交必须使用与 HDFS 归档相同的主目录以及站点 Hive Metastore，禁止回退到本地 Derby。
      require(spark.sparkContext.master == "yarn" && fs.getUri.getScheme == "hdfs" &&
        fs.getHomeDirectory == fs.getWorkingDirectory && new HiveConf().get("hive.metastore.uris", "").trim.nonEmpty &&
        uri.matches("readyrec-[A-Za-z0-9][A-Za-z0-9_-]{0,95}/deliveries"))
      new Path(fs.getHomeDirectory, uri)
    }
    fs.makeQualified(path)
  }
  private val source = new Path(root, "versions/" + id)
  private val location = new Path(root, "hive/" + table.mkString("/"))
  private val output = new Path(location, id + "/data")
  require(output.toString.matches("(file:/|hdfs://[A-Za-z0-9._:-]+/)[a-zA-Z0-9/_.-]+"))

  // 某些本机 Hadoop 实现会直接返回符号链接目标的状态，需先使用 NIO 检查链接自身。
  private def status(path: Path) = {
    require(!local || !Files.isSymbolicLink(Paths.get(path.toUri)))
    val st = fs.getFileLinkStatus(path)
    require(!st.isSymlink)
    st
  }

  private def directory(path: Path): Unit = require(status(path).isDirectory)

  /** 按原回执验证每片字节，拒绝多余文件。仅认可封存清单中的格式 1、完整批次和覆盖键。 */
  private def verifySource(): Unit = {
    def read(name: String, limit: Int): Array[Byte] = {
      val file = new Path(source, name)
      val st = status(file)
      require(st.isFile && st.getLen > 0 && st.getLen <= limit)
      val data = new Array[Byte](st.getLen.toInt)
      val in = fs.open(file)
      try in.readFully(data) finally in.close()
      data
    }
    Vector(root, source.getParent, source).foreach(directory)
    val raw = read("manifest.json", 8 << 20)
    require(sha(raw) == marker && new String(read("_SUCCESS", 64), StandardCharsets.US_ASCII) == marker)
    val manifest = json.readTree(raw)
    val parts = manifest.path("parts")
    require(manifest.path("format").asInt == 1 && batch.fields.asScala.forall(e =>
      manifest.path(e.getKey) == e.getValue) && parts.isArray && parts.size > 0 &&
      parts.size <= 32768 && parts.size % 2 == 0 && fs.listStatus(source).length == 4)
    val roles = Vector("data", "coverage")
    roles.foreach { name =>
      val folder = new Path(source, name)
      directory(folder)
      require(fs.listStatus(folder).length * 2 == parts.size)
    }
    parts.elements.asScala.zipWithIndex.foreach { case (p, i) =>
      val path = roles(i % 2) + f"/part-${i / 2}%05d.parquet"
      require(p.path("relative_path").asText == path)
      val file = new Path(source, path)
      val st = status(file)
      require(st.isFile && st.getLen == p.path("bytes").asLong &&
        st.getLen > 0 && st.getLen <= (32 << 20) && streamDigest(fs.open(file)) == p.path("sha256").asText)
    }
  }

  private def describe(suffix: String): Vector[(String, String)] =
    spark.sql(s"DESCRIBE FORMATTED $target $suffix").take(257).toVector.map { row =>
      row.getString(0).trim.stripSuffix(":") -> Option(row.getString(1)).getOrElse("").trim
    }

  private def checkTable(): Unit = {
    require(spark.conf.get("spark.sql.catalogImplementation") == "hive")
    Vector(location.getParent.getParent, location.getParent, location).foreach(directory)
    val meta = describe("")
    val types = Vector("string", "string", "int", "string", "string", "bigint", "string") ++
      Vector.fill(3)("string")
    val parts = meta.dropWhile(_._1 != "# Partition Information").drop(1)
      .dropWhile(_._1.startsWith("#")).takeWhile(_._1.nonEmpty)
    require(meta.size <= 256 && meta.take(10) == all.zip(types) && parts == partitions.zip(types.takeRight(3)))
    require(meta.contains("Type" -> "EXTERNAL") && meta.contains("Provider" -> "hive") &&
      meta.contains("InputFormat" -> "org.apache.hadoop.hive.ql.io.parquet.MapredParquetInputFormat") &&
      meta.contains("Serde Library" -> "org.apache.hadoop.hive.ql.io.parquet.serde.ParquetHiveSerDe") &&
      meta.exists { case (key, value) => key == "Location" && new Path(value) == location })
  }

  private def existing: Vector[String] =
    spark.sql(s"SHOW PARTITIONS $target PARTITION (${predicates.last})").take(2).map(_.getString(0)).toVector

  /** 交付键含空结果。聚合核查名次连续、主键唯一及每人实际明细数，保留 ID 中的前导零。 */
  private def projected(): DataFrame = {
    val details = spark.read.parquet(new Path(source, "data").toString)
    val coverage = spark.read.parquet(new Path(source, "coverage").toString)
    val valid = col("business_date") === date.toString && col("scene") === scene &&
      col("delivery_id") === id && col("build_id") === spec.path("build_id").asText &&
      col("generation") === spec.path("expected_generation").asLong &&
      col("valid_until") === Timestamp.from(expiry) && length(col("reason")) > 0 && length(col("item_id")) > 0
    val counts = details.groupBy("query_key").agg(count(lit(1)).as("n"), countDistinct("rank").as("ranks"),
      countDistinct("item_id").as("items"), min("rank").as("first"), max("rank").as("last"),
      min(when(valid, 1).otherwise(0)).as("valid"))
    val aligned = coverage.join(counts, Seq("query_key"), "full")
    val ok = length(col("query_key")) > 0 && col("count").between(0, k) &&
      ((col("count") === 0 && col("n").isNull) ||
        (col("n") === col("count") && col("n") === col("ranks") && col("n") === col("items") &&
          col("first") === 1 && col("last") === col("n") && col("valid") === 1))
    val check = aligned.agg(count(lit(1)), countDistinct("query_key"), sum("count"),
      sum(when(col("count") === 0, 1).otherwise(0)), min(when(ok, 1).otherwise(0))).head()
    require(check.getLong(0) == keys && check.getLong(1) == keys && check.getLong(2) == rows &&
      check.getLong(3) == empty && check.getInt(4) == 1)
    details.select(col("query_key"), col("item_id"), col("rank"), col("reason"), col("build_id"),
      col("generation"), lit(until)).toDF(columns: _*)
  }

  private def compare(expected: DataFrame, actual: DataFrame): Unit = {
    // projected 已验证每个 (query_key, rank) 唯一，目标包含全部源行且总行数相同，
    // 因而不可能多行或重复。用集合差避开 Spark 3.3.0 的 exceptAll 键列绑定问题。
    require(actual.count() == rows && expected.except(actual).isEmpty)
  }

  /** Hive 只投影登记列，可能隐藏多余物理列。逐片核对顺序、物理类型、逻辑类型和实际行数。 */
  private def physical(folder: Path): Unit = {
    directory(folder)
    val kinds = Vector(BINARY, BINARY, INT32, BINARY, BINARY, INT64, BINARY)
    val files = fs.listStatus(folder)
    require(files.length <= 32769)
    val count = files.iterator.map { file =>
      val path = file.getPath
      require(path.getParent == folder && status(path).isFile)
      if (path.getName == "_SUCCESS") 0L
      else {
        require(path.getName.startsWith("part-") && path.getName.endsWith(".parquet"))
        val reader = ParquetFileReader.open(HadoopInputFile.fromPath(path, conf))
        try {
          val fields = reader.getFooter.getFileMetaData.getSchema.getFields.asScala.toVector
          require(fields.map(_.getName) == columns)
          fields.zip(kinds).foreach { case (field, kind) =>
            require(field.isPrimitive && !field.isRepetition(Type.Repetition.REPEATED) &&
              field.asPrimitiveType().getPrimitiveTypeName == kind)
            val logical = if (kind == BINARY) LogicalTypeAnnotation.stringType() else null
            require(field.getLogicalTypeAnnotation == logical)
          }
          reader.getRecordCount
        } finally reader.close()
      }
    }.sum
    require(count == rows)
  }

  private def stage(expected: DataFrame): Unit = {
    require(!fs.exists(output.getParent))
    val temp = new Path(location, ".stage-" + UUID.randomUUID())
    try {
      val data = new Path(temp, "data")
      expected.write.mode("errorifexists").parquet(data.toString)
      physical(data)
      compare(expected, spark.read.parquet(data.toString))
      checkTable()
      require(existing.isEmpty && expiry.isAfter(Instant.now()))
      FileContext.getFileContext(fs.getUri, conf).rename(temp, output.getParent, Options.Rename.NONE)
    } finally {
      if (fs.exists(temp)) fs.delete(temp, true)
    }
  }

  private def confirm(expected: DataFrame): Unit = {
    checkTable()
    require(existing == Vector(mapping.map { case (k, v) => k + "=" + v }.mkString("/")))
    val details = describe(partition).dropWhile(!_._1.contains("Detailed Partition Information"))
      .drop(1).takeWhile(!_._1.startsWith("#"))
    require(details.filter(_._1 == "Location").map(p => new Path(p._2)) == Vector(output))
    directory(output.getParent)
    physical(output)
    compare(expected, spark.sql(query))
  }

  def run(): ObjectNode = {
    val result = json.createObjectNode()
    var attempted = false
    try {
      checkTable()
      if (action == "commit" || action == "prepare") require(existing.isEmpty && expiry.isAfter(Instant.now()))
      if (action != "prepare") {
        verifySource()
        val data = projected()
        if (action == "commit") {
          stage(data)
          require(expiry.isAfter(Instant.now()))
          attempted = true
          spark.sql(s"ALTER TABLE $target ADD $partition LOCATION '$output'")
        }
        confirm(data)
        if (action == "preview") {
          require(expiry.isAfter(Instant.now()))
          val sql = query + s" ORDER BY ${quoted(columns.head)}, ${quoted(columns(2))} LIMIT 10"
          val preview = result.putArray("rows")
          spark.sql(sql).take(10).foreach { row =>
            val values = preview.addArray()
            row.toSeq.foreach(value => values.add(value.toString))
          }
          require(preview.size == math.min(rows, 10) && expiry.isAfter(Instant.now()))
          result.put("sql", sql)
        }
      }
      result.put("status", "verified").put("marker", marker).put("row_count", rows)
    } catch {
      // 仅在确定本次从未向元数据服务发送登记命令时报告拒绝。其他情况按同一交付号查证。
      case NonFatal(err) if action == "commit" && !attempted => SparkHive.rejected(err)
    }
  }
}
