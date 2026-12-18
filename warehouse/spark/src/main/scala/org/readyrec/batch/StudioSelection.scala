package org.readyrec.batch

import com.fasterxml.jackson.databind.{JsonNode,ObjectMapper}
import org.apache.hadoop.fs.Path
import org.apache.spark.sql.{Row,DataFrame,SparkSession}
import scala.collection.JavaConverters._
import scala.collection.mutable

/** A selector produces a subset of the input columns, not prediction scores.
  * Merge weighted, centered second moments in O(d²) space per partition.
  * Validation and test examples contribute counts only. */
private[batch] object StudioSelection {
  def supports(config:JsonNode):Boolean=Set("variance","correlation")(config.path("algorithm").asText(""))
  private final class Moments(d:Int,full:Boolean) extends Serializable {
    val counts=Array.fill[Long](3)(0L)
    private val delta=new Array[Double](d)
    val mean=new Array[Double](d)
    val matrix=new Array[Double](if(full)d*d else d)
    var mass=0.0
    def add(row:Row):Moments={
      val fold=row.getString(0) match {
        case "train"=>0
        case "valid"=>1
        case "test"=>2
        case _=>throw new IllegalArgumentException("invalid split")
      }
      counts(fold)+=1
      val w=row.getDouble(1)
      require(w>=0 && java.lang.Double.isFinite(w))
      if(fold==0 && w>0){
        val x=row.getSeq[Double](2)
        require(x.size==d)
        val total=mass+w
        var j=0
        while(j<d){
          delta(j)=x(j)-mean(j)
          mean(j)+=delta(j)*(w/total)
          var k=if(full)0 else j
          while(k<=j){
            matrix(if(full)j*d+k else j)+=w*delta(j)*(x(k)-mean(k))
            k+=1
          }
          j+=1
        }
        mass=total
      }
      this
    }
    def merge(other:Moments):Moments={
      counts.indices.foreach(i=>counts(i)+=other.counts(i))
      if(other.mass>0){
        val total=mass+other.mass
        val adjust=(mass/total)*other.mass
        for(j<-0 until d){
          delta(j)=other.mean(j)-mean(j)
          mean(j)+=delta(j)*(other.mass/total)
          for(k<-(if(full)0 else j) to j){
            val index=if(full)j*d+k else j
            matrix(index)+=other.matrix(index)+delta(j)*delta(k)*adjust
          }
        }
        mass=total
      }
      this
    }
    def cov(j:Int,k:Int):Double=matrix(if(full)math.max(j,k)*d+math.min(j,k) else j)/mass
  }

  def train(spark:SparkSession,frame:DataFrame,config:JsonNode,root:String):Map[String,Double]={
    val p=config.path("params")
    val full=config.path("algorithm").asText=="correlation"
    val order=config.path("order").elements.asScala.map{n=>
      require(n.isIntegralNumber && n.canConvertToInt)
      n.asInt
    }.toVector
    val d=order.length
    val floor=p.path("variance").asDouble(-1)
    val ceiling=p.path("correlation").asDouble(-1)
    require(supports(config) && d>=1 && d<=32 && order.sorted==(0 until d).toVector)
    require(java.lang.Double.isFinite(floor) && floor>=0 && (if(full)ceiling>0 && ceiling<=1 else ceiling==0))
    val stats=frame.select("split","weight","x").rdd.treeAggregate(new Moments(d,full))(
      (a,r)=>a.add(r),(a,b)=>a.merge(b))
    require(stats.counts.forall(_>0) && stats.mass>0 && java.lang.Double.isFinite(stats.mass))
    require(stats.matrix.forall(java.lang.Double.isFinite) && stats.mean.forall(java.lang.Double.isFinite))
    val keep=mutable.ArrayBuffer.empty[Int]
    order.foreach{j=>
      if(stats.cov(j,j)>floor && (!full || keep.forall{k=>
        val corr=stats.cov(j,k)/math.sqrt(stats.cov(j,j))/math.sqrt(stats.cov(k,k))
        math.abs(corr)<ceiling
      }))keep+=j
    }
    require(keep.nonEmpty,"all features excluded")
    val json=new ObjectMapper()
    val model=json.createObjectNode().put("format",1).put("width",d).put("algorithm",config.path("algorithm").asText)
    val cols=model.putArray("columns")
    keep.sorted.foreach(j=>cols.addObject().put("index",j).put("mean",stats.mean(j)).put("scale",math.sqrt(stats.cov(j,j))))
    val file=new Path(root,"selection.json")
    val fs=file.getFileSystem(spark.sparkContext.hadoopConfiguration)
    val out=fs.create(file,false)
    try out.write(json.writeValueAsBytes(model)) finally out.close()
    val in=fs.open(file)
    try require(json.readTree(in)==model,"selection reload mismatch") finally in.close()
    val metrics=mutable.Map("train/input_width"->d.toDouble,"train/selected"->keep.size.toDouble,
      "train/retention"->(keep.size.toDouble/d))
    Seq("train","valid","test").zipWithIndex.foreach{case(key,i)=>metrics(key+"/rows")=stats.counts(i).toDouble}
    order.foreach(j=>metrics("train/selected_"+j)=if(keep.contains(j))1.0 else 0.0)
    metrics.toMap
  }
}
