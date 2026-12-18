package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import com.fasterxml.jackson.databind.node.ObjectNode
import org.apache.spark.rdd.RDD
import org.apache.spark.sql.{DataFrame,SparkSession}
import org.apache.spark.storage.StorageLevel
import scala.collection.JavaConverters._
import scala.collection.mutable

import StudioRank.Result
import StudioRankMath.finite

/** An inference edge carries a ranked candidate list, never a training column.
  * The graph driver checks each immutable upstream artifact before calling us.
  * Source keys never leave the Spark gateway. */
private[batch] object StudioCascade {
  final case class Edge(id:String,attempt:String,digest:String,weight:Double)
  final case class Node(id:String,algorithm:String,stage:String,pool:Int,limit:Int,
      last:Boolean,groupLimit:Int,diversity:Double,inputs:Vector[Edge])
  final case class Candidate(item:String,origins:Vector[String])
  final case class Pool(incoming:Int,items:Vector[Candidate])
  type Pools=RDD[(String,Pool)]
  private def identifier(id:String)=id.matches("[a-zA-Z][a-zA-Z0-9_]{0,23}")
  private val stages=Set("recall","coarse","rank","rerank")
  private val sceneModels=Set("torch_multiscene","torch_hinet")

  def node(c:JsonNode,config:JsonNode):Node={
    val id=c.path("id").asText("")
    val stage=c.path("stage").asText("")
    val algorithm=config.path("algorithm").asText("")
    val params=config.path("params")
    val group=params.path("group_limit").asInt
    val top=params.path("top_k").asInt
    val pool=params.path("pool").asInt
    val limit=c.path("limit").asInt
    val last=c.path("final").asBoolean(false)
    val diversity=c.path("diversity").asDouble(0.0)
    require(identifier(id) && stages(stage) && algorithm.matches("[a-z][a-z0-9_]{0,47}") &&
      algorithm!="hybrid" && group>0 && group<=20 && top>0 && top<=20 && pool>=top && pool<=100)
    require(c.path("limit").isInt && limit>0 && limit<=pool && (!last || limit==top))
    require(finite(diversity) && diversity>=0 && diversity<=1)
    require(!c.hasNonNull("inputs") || c.path("inputs").isArray)
    val parents=c.path("inputs").elements.asScala.map{p=>
      val edge=Edge(p.path("id").asText(""),p.path("attempt").asText(""),
        p.path("output_digest").asText(""),p.path("weight").asDouble)
      require(identifier(edge.id) && edge.id!=id && edge.attempt.matches("a_[0-9a-f]{32}") &&
        edge.digest.matches("[0-9a-f]{64}") && finite(edge.weight) && edge.weight>0)
      edge
    }.toVector.sortBy(_.id)
    require(parents.size<12 && parents.map(_.id).distinct.size==parents.size &&
      parents.map(_.attempt).distinct.size==parents.size && parents.isEmpty==(stage=="recall"))
    require(!sceneModels(algorithm) || (last && parents.nonEmpty))
    Node(id,algorithm,stage,pool,limit,last,group,diversity,parents)
  }

  private def origins(reason:String,parent:String):Vector[String]={
    require(reason!=null && reason.length<=360)
    val parts=reason.stripSuffix("+mmr").split("@",-1)
    require(parts.length==2 && parts.head.matches("[A-Z][A-Z0-9_]{0,47}"))
    val names=parts.last.split(",",-1).toVector
    require(names.size<12 && names.distinct==names && names.forall(identifier) && names.last==parent,
      "unbound upstream lineage")
    names
  }

  /** The same item may occur once per branch. Sum reciprocal ranks only,
    * never raw scores from unrelated models. Empty paths remain explicit. */
  def merge(n:Node,user:String,entries:Iterable[(Int,Result)]):Pool={
    val byRoute=entries.groupBy(_._1)
    require(byRoute.size==n.inputs.size,"missing source for subject")
    val scores=mutable.Map.empty[String,Double]
    val paths=mutable.Map.empty[String,Vector[String]]
    var count=0
    n.inputs.zipWithIndex.foreach{case(edge,i)=>
      val rows=byRoute(i).iterator.map(_._2).toVector.sortBy(_.rank)
      require(rows.nonEmpty && rows.size<=100 && rows.forall(r=>r.subject==user && finite(r.score)))
      if(rows.head.rank==0){
        require(rows.size==1 && rows.head.item=="" && rows.head.reason=="NO_CANDIDATE")
      }else{
        val seen=mutable.HashSet.empty[String]
        rows.zipWithIndex.foreach{case(r,j)=>
          require(r.rank==j+1 && r.item.nonEmpty && seen.add(r.item),"invalid upstream ranks")
          val source=origins(r.reason,edge.id)
          require(!source.contains(n.id))
          val total=scores.getOrElse(r.item,0.0)+edge.weight/(60.0+r.rank)
          require(finite(total))
          scores(r.item)=total
          paths(r.item)=(paths.getOrElse(r.item,Vector.empty)++source).distinct
          count+=1
        }
      }
    }
    val items=scores.keys.toVector.sortBy(item=>(-scores(item),item)).take(n.pool)
    Pool(count,items.map(item=>Candidate(item,paths(item))))
  }

  def prepare(spark:SparkSession,n:Node,stats:ObjectNode,load:Edge=>DataFrame):Option[Pools]={
    stats.put("cascade/inputs",n.inputs.size).put("cascade/diversity",n.diversity)
    if(n.inputs.isEmpty)return None
    val sources=n.inputs.zipWithIndex.map{case(edge,i)=>
      val frame=load(edge)
      frame.select("subject","item","reason","rank","score").rdd.map{r=>
        require(!r.anyNull)
        val x=Result(r.getString(0),r.getString(1),r.getString(2),r.getInt(3),r.getDouble(4))
        (x.subject,(i,x))
      }
    }
    val pools=spark.sparkContext.union(sources).groupByKey(12).map{case(user,rows)=>
      user->merge(n,user,rows)
    }.persist(StorageLevel.MEMORY_AND_DISK_SER)
    val (in,size)=pools.values.map(p=>(p.incoming.toLong,p.items.size.toLong)).fold((0L,0L)){
      case((a,b),(c,d))=>(a+c,b+d)
    }
    stats.put("cascade/incoming",in).put("cascade/candidates",size).put("cascade/excluded",in-size)
    Some(pools)
  }

  /** Resolve score ties with the previous ordering. For the output node only,
    * use the same rank-normalized category penalty as local delivery MMR.
    * The displayed score stays the model score, not the selection utility. */
  def select(n:Node,user:String,pool:Option[Pool],scored:Vector[(String,Double)],group:String=>String):Iterator[Result]={
    require(scored.length<=n.pool && scored.forall{case(i,x)=>i.nonEmpty && finite(x)} &&
      scored.map(_._1).distinct.size==scored.size)
    val prior=pool.map(_.items).getOrElse(scored.map(x=>Candidate(x._1,Vector.empty)))
    val scores=scored.toMap
    val ranks=prior.filter(x=>scores.contains(x.item)).zipWithIndex.sortBy{case(c,i)=>(-scores(c.item),i)}.map(_._1)
    require(ranks.length==scores.size,"unrequested item in response")
    val algorithm=n.algorithm.toUpperCase(java.util.Locale.ROOT)
    def output(c:Candidate,position:Int,moved:Boolean):Result={
      require(c.origins.size<12)
      val reason=algorithm+"@"+(c.origins:+n.id).mkString(",")+(if(moved)"+mmr" else "")
      Result(user,c.item,reason,position,scores(c.item))
    }
    if(ranks.isEmpty)return Iterator.single(Result(user,"","NO_CANDIDATE",0,0.0))
    if(!n.last)return ranks.iterator.take(n.limit).zipWithIndex.map{case(c,i)=>output(c,i+1,false)}
    val left=mutable.ArrayBuffer(ranks.zipWithIndex:_*)
    val groups=mutable.Map.empty[String,Int].withDefaultValue(0)
    val selected=mutable.ArrayBuffer.empty[Result]
    val penalty=n.diversity
    while(selected.size<n.limit && left.nonEmpty){
      var index= -1
      var best=Double.NegativeInfinity
      var first= -1
      var i=0
      while(i<left.length){
        val (candidate,rank)=left(i)
        val g=group(candidate.item)
        if(g.isEmpty || groups(g)<n.groupLimit){
          if(first<0)first=i
          val cost=if(g.nonEmpty && groups(g)>0)penalty else 0.0
          val value=(1.0-penalty)*61.0/(61+rank)-cost
          if(value>best){best=value;index=i}
        }
        i+=1
      }
      if(index<0)left.clear()
      else{
        val c=left.remove(index)._1
        val g=group(c.item)
        if(g.nonEmpty)groups(g)+=1
        selected+=output(c,selected.size+1,index!=first)
      }
    }
    selected.iterator
  }

  private def aligned[T:scala.reflect.ClassTag](rows:RDD[(String,T)],pools:Option[Pools]):RDD[(String,(T,Option[Pool]))]=
    pools match{
      case None=>rows.mapValues(x=>(x,None:Option[Pool]))
      case Some(p)=>rows.fullOuterJoin(p).mapValues{case(data,items)=>
        require(data.nonEmpty && items.nonEmpty,"subject missing from cascade")
        (data.get,items)
      }
    }

  def cpu(spark:SparkSession,features:DataFrame,config:JsonNode,root:String,n:Node,pools:Option[Pools]):DataFrame={
    import spark.implicits._
    val o=StudioRankMath.options(config)
    require(o.rec && o.algorithm==n.algorithm)
    val saved=spark.sparkContext.broadcast(StudioModels.reload(spark,config,root,o))
    val input=StudioModels.inputs(features,o).map(rows=>(rows.head.user,rows))
    aligned(input,pools).flatMap{case(user,(rows,pool))=>
      val model=saved.value
      val scores=StudioRank.scorePool(rows,model,o,pool.map(_.items.map(_.item)))
      select(n,user,pool,scores,i=>model.catalog.items(model.catalog.ids(i)).group)
    }.toDF()
  }

  /** Exactly one output per supplied key, either a score or an explicit
    * scene rejection. A completely rejected pool also carries rank zero. */
  def checked(n:Node,user:String,pool:Option[Pool],rows:Iterable[Result],seen:Set[String],catalog:Map[String,String]):Iterator[Result]={
    val rejected=rows.filter(_.rank== -1).toVector
    val ranked=rows.filter(_.rank>0).toVector.sortBy(_.rank)
    val keys=(ranked++rejected).map(_.item)
    val empty=rows.filter(_.rank==0)
    require(keys.size<=n.pool && keys.distinct.size==keys.size && keys.forall(i=>catalog.contains(i) && !seen(i)))
    require(rows.size==keys.size+empty.size && rows.forall(r=>r.subject==user && finite(r.score)))
    require(if(ranked.isEmpty)empty.size==1 && empty.head.item=="" && empty.head.reason=="NO_CANDIDATE" else empty.isEmpty)
    require(ranked.indices.forall(i=>ranked(i).rank==i+1),"invalid GPU ranks")
    require(rejected.isEmpty || (sceneModels(n.algorithm) && rejected.forall(_.reason=="INELIGIBLE")))
    require(pool.forall(_.items.map(_.item).toSet==keys.toSet),"GPU candidate set drift")
    select(n,user,pool,ranked.map(r=>r.item->r.score),catalog)
  }

  def gpu(spark:SparkSession,features:DataFrame,n:Node,pools:Option[Pools],predictions:DataFrame):DataFrame={
    import spark.implicits._
    val entries=features.filter($"split"==="train" && $"weight">0).select("item","group").distinct.take(4097)
    val catalog=entries.map(r=>r.getString(0)->r.getString(1)).toMap
    require(catalog.nonEmpty && catalog.size==entries.length && catalog.size<=4096,"inconsistent item groups")
    val items=spark.sparkContext.broadcast(catalog)
    val history=features.select("user","item","weight").rdd.map{r=>
      r.getString(0)->(if(r.getDouble(2)>0)r.getString(1) else "")
    }.groupByKey(12).mapValues(_.iterator.filter(_.nonEmpty).toSet)
    val scores=predictions.as[Result].rdd.map(r=>r.subject->r).groupByKey(12)
    val grouped=scores.fullOuterJoin(history).mapValues{case(rows,seen)=>
      require(rows.nonEmpty && seen.nonEmpty,"subject missing from GPU response")
      (rows.get,seen.get)
    }
    aligned(grouped,pools).flatMap{case(user,((rows,seen),pool))=>
      checked(n,user,pool,rows,seen,items.value)
    }.toDF()
  }
}
