package org.readyrec.batch

import com.fasterxml.jackson.databind.ObjectMapper
import java.net.URI
import java.sql.{DriverManager, Statement}
import java.time.Instant
import java.util.concurrent.atomic.AtomicReference
import scala.util.Try

/** 只登记管理员预建表的新分区。参数来自受信父进程的匿名管道。 */
object HiveDelivery {
  private val schema = Vector("seed_id" -> "string", "item_id" -> "string", "pos" -> "int",
    "reason" -> "string", "build_id" -> "string", "generation" -> "bigint", "valid_until" -> "string",
    "dt" -> "string", "scene" -> "string", "delivery_id" -> "string")

  def main(args: Array[String]): Unit = {
    require(args.isEmpty)
    val input = new ObjectMapper().readTree(System.in)
    def field(k: String) = input.path(k).asText("")
    val url = field("url")
    val table = field("table")
    val dt = field("dt")
    val scene = field("scene")
    val id = field("id")
    val location = field("location")
    require(url.startsWith("jdbc:hive2://"))
    require(table.matches("[a-z][a-z0-9_]{0,63}[.][a-z][a-z0-9_]{0,63}"))
    require(dt.matches("[0-9]{8}") && scene.matches("[a-z][a-z0-9_]{0,31}"))
    require(id.matches("[A-Za-z0-9][A-Za-z0-9_.-]{0,127}"))
    require(location.matches("(file:/|hdfs://[a-zA-Z0-9._:-]+/)[a-zA-Z0-9/_.-]+"))
    require(location.endsWith("/versions/" + id + "/data"))
    val expected = new URI(location)
    require(expected.normalize() == expected)
    val spec = s"PARTITION (dt='$dt', scene='$scene', delivery_id='$id')"
    val active = new AtomicReference[Statement]()
    sys.addShutdownHook { Option(active.get()).foreach(s => Try(s.cancel())) }
    Class.forName("org.apache.hive.jdbc.HiveDriver")
    DriverManager.setLoginTimeout(5)
    val connection = DriverManager.getConnection(url, field("user"), field("password"))
    try {
      val s = connection.createStatement()
      active.set(s)
      try {
        s.setQueryTimeout(35)
        def query(sql: String): Vector[Vector[String]] = {
          val r = s.executeQuery(sql)
          try {
            val width = r.getMetaData.getColumnCount
            val rows = Vector.newBuilder[Vector[String]]
            var n = 0
            while (r.next()) {
              n += 1
              require(n <= 256)
              rows += Vector.tabulate(width)(i => Option(r.getString(i+1)).getOrElse("").trim)
            }
            rows.result()
          } finally r.close()
        }
        val description = query(s"DESCRIBE FORMATTED $table")
        require(description.take(10).map(v => v.head -> v(1)) == schema)
        val partitionColumns = description.dropWhile(_.head != "# Partition Information").drop(1)
          .dropWhile(row => row.head.isEmpty || row.head.startsWith("#")).takeWhile(_.head.nonEmpty)
        require(partitionColumns.map(v => v.head -> v(1)) == schema.takeRight(3))
        require(description.exists(v => v.head.stripSuffix(":") == "Type" && v(1) == "EXTERNAL") ||
          description.exists(v => v.head.stripSuffix(":") == "Table Type" && v(1) == "EXTERNAL_TABLE"))
        require(description.exists(v => v.head.stripSuffix(":") == "InputFormat" && v(1).endsWith("MapredParquetInputFormat")))
        def partitions = query(s"SHOW PARTITIONS $table PARTITION (delivery_id='$id')").map(_.head)
        if (field("action") == "prepare") {
          require(partitions.isEmpty)
        } else {
          if (field("action") == "commit") {
            require(partitions.isEmpty && Instant.parse(field("until")).isAfter(Instant.now()))
            s.execute(s"ALTER TABLE $table ADD $spec LOCATION '$location'")
          } else require(field("action") == "lookup")
          require(partitions == Vector(s"dt=$dt/scene=$scene/delivery_id=$id"))
          val details = query(s"DESCRIBE FORMATTED $table $spec")
          val loc = details.dropWhile(!_.head.contains("Detailed Partition Information")).drop(1)
            .takeWhile(!_.head.startsWith("#")).filter(v => v.head.stripSuffix(":") == "Location")
          require(loc.length == 1 && new URI(loc.head(1).stripSuffix("/")) == expected)
          val values = query(s"""SELECT count(*), min(generation), max(generation), min(build_id), max(build_id),
              min(valid_until), max(valid_until) FROM $table
              WHERE dt='$dt' AND scene='$scene' AND delivery_id='$id'""")
          require(values == Vector(Vector(field("rows"), field("generation"), field("generation"),
            field("build"), field("build"), field("until"), field("until"))))
        }
      } finally { active.set(null); s.close() }
    } finally connection.close()
    System.out.println("VERIFIED")
  }
}
