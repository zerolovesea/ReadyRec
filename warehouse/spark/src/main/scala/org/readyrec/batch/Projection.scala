package org.readyrec.batch

import com.fasterxml.jackson.databind.ObjectMapper
import java.sql.{DriverManager, Statement}
import java.util.concurrent.atomic.AtomicReference
import scala.collection.JavaConverters._
import scala.util.Try

/** HiveServer2 和 Spark Thrift Server 的小表投影。只接受受信父进程的匿名管道。 */
object Projection {
  private val identifier = "[\\p{L}_][\\p{L}\\p{N}_]{0,127}"

  private def quote(name: String): String = {
    require(name.matches(identifier))
    "`" + name + "`"
  }

  /** 按不可变业务分区读取至多 10000 行，不输出 JDBC 凭据、SQL 或驱动错误。 */
  def main(args: Array[String]): Unit = {
    require(args.isEmpty)
    val json = new ObjectMapper()
    val input = json.readTree(System.in)
    val url = input.path("url").asText("")
    require(url.startsWith("jdbc:hive2://"))
    val columns = input.get("columns").elements.asScala.map(_.asText).toVector
    require(columns.nonEmpty && columns.length <= 64 && columns.distinct == columns)
    val view = input.path("view").asText("").split("[.]").map(quote)
    require(view.length >= 1 && view.length <= 2)
    val part = quote(input.path("partition").asText(""))
    val dt = input.path("dt").asText("")
    require(dt.matches("[0-9]{8}"))
    val sql = "SELECT " + columns.map(quote).mkString(",") + " FROM " + view.mkString(".") +
      " WHERE " + part + " = ? LIMIT 10001"
    val active = new AtomicReference[Statement]()
    sys.addShutdownHook { Option(active.get()).foreach(s => Try(s.cancel())) }
    Class.forName("org.apache.hive.jdbc.HiveDriver")
    DriverManager.setLoginTimeout(5)
    val connection = DriverManager.getConnection(url, input.path("user").asText, input.path("password").asText)
    try {
      val statement = connection.prepareStatement(sql)
      try {
        active.set(statement)
        statement.setString(1, dt)
        statement.setFetchSize(512)
        statement.setQueryTimeout(25)
        val result = statement.executeQuery()
        try {
          val meta = result.getMetaData
          require(meta.getColumnCount == columns.length)
          columns.indices.foreach(i => require(meta.getColumnLabel(i + 1).split("[.]").last == columns(i)))
          val out = json.getFactory.createGenerator(System.out)
          out.writeStartObject()
          out.writeArrayFieldStart("columns")
          columns.foreach(c => out.writeString(c))
          out.writeEndArray()
          out.writeArrayFieldStart("rows")
          var count = 0
          while (result.next()) {
            count += 1
            require(count <= 10000)
            out.writeStartArray()
            columns.indices.foreach(i => out.writeString(result.getString(i + 1)))
            out.writeEndArray()
          }
          out.writeEndArray()
          out.writeEndObject()
          out.close()
        } finally result.close()
      } finally {
        active.set(null)
        statement.close()
      }
    } finally connection.close()
  }
}
