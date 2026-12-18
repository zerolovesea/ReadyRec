package org.readyrec.batch

import com.fasterxml.jackson.databind.JsonNode
import java.nio.file.{Files,Path,Paths}
import java.security.MessageDigest
import java.util.zip.{GZIPInputStream,GZIPOutputStream}
import org.apache.hadoop.fs.{FileSystem,Path=>HPath}
import org.apache.spark.sql.{DataFrame,SparkSession}
import scala.collection.JavaConverters._
import scala.util.Try
import StudioCascade._
import StudioRank.Result

/** Local Spark regression. CPU models are fitted and reloaded. The GPU boundary
  * test uses a deterministic fixture receipt, no remote host or user data. */
object CascadeLocalSpec {
  private val json=StudioGraph.json
  private def rejects(f: => Any):Unit=require(Try(f).isFailure,"invalid cascade accepted")
  private def edge(id:String,w:Double)=Edge(id,"a_"+f"${id.hashCode}%032x","2"*64,w)
  private def packet(n:Node,cfg:JsonNode):JsonNode={
    val request=json.createObjectNode().put("phase","predict")
    request.set[JsonNode]("config",cfg)
    val cascade=request.putObject("cascade").put("id",n.id).put("stage",n.stage).put("final",n.last)
      .put("limit",n.limit).put("diversity",n.diversity)
    val edges=cascade.putArray("inputs")
    for(p<-n.inputs.reverse)edges.addObject().put("id",p.id).put("attempt",p.attempt)
      .put("output_digest",p.digest).put("weight",p.weight)
    json.readTree(json.writeValueAsBytes(request))
  }
  private def unit():Unit={
    val a=edge("a",1.0)
    val b=edge("b",2.0)
    val n=Node("c","rank_lr","coarse",3,3,false,1,0,Vector(a,b))
    val cfg=StudioRankSpec.config("rank_lr")
    val parsed=n.copy(pool=10)
    require(node(packet(parsed,cfg).get("cascade"),cfg)==parsed)
    for(bad<-Seq(n.copy(stage="recall"),n.copy(id="../escape"),n.copy(limit=11),n.copy(limit=0),
        n.copy(inputs=Vector(a,a)),n.copy(inputs=Vector(a,a.copy(id="b"))),
        n.copy(inputs=Vector(a.copy(weight=0))),n.copy(inputs=Vector(a.copy(attempt="../escape"))),
        n.copy(inputs=Vector(a.copy(digest="changed")))))
      rejects(node(packet(bad,cfg).get("cascade"),cfg))
    def row(item:String,origin:String,rank:Int)=Result("u",item,"POPULAR@"+origin,rank,100.0-rank)
    val aa=Vector(0->row("X","a",1),0->row("Y","a",2))
    val bb=Vector(1->row("Z","b",1),1->row("Y","b",2))
    val pool=merge(n,"u",aa++bb)
    require(pool.incoming==4 && pool.items.map(_.item)==Vector("Y","Z","X"))
    require(pool.items.head.origins==Vector("a","b"))
    require(merge(n.copy(pool=2),"u",bb++aa).items==pool.items.take(2))
    rejects(merge(n,"u",aa))
    rejects(merge(n,"u",aa++bb:+(1->row("Z","b",3))))
    rejects(merge(n,"u",aa++bb:+(1->row("Q","b",5))))
    rejects(merge(n,"u",aa++bb:+(1->row("Q","a",3))))
    val scores=Vector("X"->1.0,"Y"->1.0,"Z"->1.0)
    val groups=Map("X"->"g","Y"->"g","Z"->"h")
    val tie=select(n,"u",Some(pool),scores,groups).toVector
    require(tie.map(_.item)==pool.items.map(_.item) && tie.head.reason=="RANK_LR@a,b,c")
    val ordered=Vector("X"->0.9,"Y"->0.8,"Z"->0.1)
    val last=n.copy(stage="rerank",last=true,groupLimit=2,diversity=0.5)
    val mmr=select(last,"u",Some(pool),ordered,groups).toVector
    require(mmr.map(_.item)==Vector("X","Z","Y") && mmr(1).reason.endsWith("+mmr"))
    val limited=select(last.copy(groupLimit=1),"u",Some(pool),ordered,groups).toVector
    require(limited.map(_.item)==Vector("X","Z"))
    val many=Vector.tabulate(100)(i=>i.toString->i.toDouble)
    require(select(n.copy(pool=100,limit=100),"u",None,many,_=>"g").size==100)
    val empty=Result("u","","NO_CANDIDATE",0,0)
    val allRejected=ordered.map{case(i,_)=>Result("u",i,"INELIGIBLE",-1,0)}
    for(alg<-Seq("torch_multiscene","torch_hinet")){
      val gpu=last.copy(algorithm=alg)
      val config=StudioRankSpec.config(alg)
      require(node(packet(gpu,config).get("cascade"),config).algorithm==alg)
      rejects(node(packet(gpu.copy(last=false),config).get("cascade"),config))
      rejects(node(packet(gpu.copy(stage="recall",inputs=Vector.empty),config).get("cascade"),config))
      require(checked(gpu,"u",Some(pool),allRejected:+empty,Set.empty,groups).toVector==Vector(empty))
      rejects(checked(gpu,"u",Some(pool),allRejected.tail:+empty,Set.empty,groups))
      rejects(checked(gpu,"u",Some(pool),allRejected:+empty,Set("X"),groups))
      rejects(checked(gpu,"u",Some(pool),allRejected:+empty,Set.empty,groups-"Z"))
      rejects(checked(gpu,"u",Some(pool),allRejected:+empty.copy(rank=1),Set.empty,groups))
      rejects(checked(gpu,"u",Some(pool),allRejected:+empty.copy(score=Double.NaN),Set.empty,groups))
      rejects(checked(gpu,"u",Some(pool),allRejected:+allRejected.head:+empty,Set.empty,groups))
    }
    rejects(checked(last.copy(algorithm="torch_stem"),"u",Some(pool),allRejected:+empty,Set.empty,groups))
    println("VERIFIED weighted fusion, tie order, MMR, group quota, 100-item pools and candidate validation")
  }

  def main(args:Array[String]):Unit={
    unit()
    val spark=SparkSession.builder().getOrCreate()
    val sc=spark.sparkContext
    require(sc.master.startsWith("local["))
    sc.setLogLevel("ERROR")
    import spark.implicits._
    val dir=Paths.get(args.head)
    val data=(for(u<-0 until 24;i<-0 until 12)yield{
      val item=(u+i)%20
      val t=i.toLong
      val split=if(i<8)"train"else if(i<10)"valid"else "test"
      val x=if((i+u)%3==0) -2.0 else 1.0
      StudioRankSpec.Sample("s"+u+"_"+i,"u"+u,"m"+item,"g"+item%4,split,t,t,
        if(x>0)1.0 else 0.0,1.0,Seq(x,i.toDouble))
    }).toDF().cache()
    try{
      val sources=scala.collection.mutable.Map.empty[String,DataFrame]
      def bind(n:Node):Option[Pools]=prepare(spark,n,json.createObjectNode(),e=>sources(e.id))
      def fit(id:String,algorithm:String,stage:String,limit:Int,inputs:Vector[Edge],last:Boolean=false):Unit={
        val cfg=StudioRankSpec.config(algorithm)
        val model=dir.resolve(id).toUri.toString
        StudioModels.train(spark,data,cfg,model)
        val req=packet(Node(id,algorithm,stage,10,limit,last,1,0,inputs),cfg)
        val n=node(req.get("cascade"),req.get("config"))
        val pools=bind(n)
        val before=pools.map(_.collect().toMap)
        val path=dir.resolve(id+"-predictions").toUri.toString
        cpu(spark,data,cfg,model,n,pools).write.parquet(path)
        val results=spark.read.parquet(path)
        require(results.columns.toSeq==Seq("subject","item","reason","rank","score"))
        val rows=results.as[Result].collect()
        val subjects=rows.groupBy(_.subject)
        require(subjects.size==24)
        subjects.foreach{case(user,list)=>
          val rec=list.filter(_.rank>0)
          require(rec.size<=limit && rec.map(_.rank).sorted.toList==(1 to rec.length).toList)
          require(rec.forall(_.reason.endsWith(id)))
          val watched=(0 until 12).map(i=>(user.drop(1).toInt+i)%20).toSet
          require(!rec.exists(r=>watched(r.item.drop(1).toInt)))
          if(last)require(rec.map(_.item.drop(1).toInt%4).distinct.length==rec.size)
          before.foreach{b=>
            val parents=b(user).items.map(_.item).toSet
            require(rec.forall(r=>parents(r.item)))
            if(!last)require(rec.length==math.min(parents.size,limit))
          }
        }
        if(id=="pop")require(subjects.values.exists(_.length>3))
        pools.foreach(_.unpersist(false))
        sources(id)=results
        println("VERIFIED "+stage+" "+algorithm+" "+rows.length+" rows")
      }
      fit("pop","popular","recall",8,Vector.empty)
      fit("cf","itemcf","recall",7,Vector.empty)
      fit("ct","content","recall",6,Vector.empty)
      fit("coarse","rank_lr","coarse",6,Vector(edge("pop",1),edge("cf",1),edge("ct",2)))
      fit("rank","rank_fm","rank",5,Vector(edge("coarse",1)))
      fit("rerank","rank_mlp","rerank",3,Vector(edge("rank",1)),true)
      val end=Node("gpu","torch_deepfm","rerank",10,3,true,1,0.25,Vector(edge("rank",1)))
      val pools=bind(end)
      val reply=exchange(spark,dir,end,pools)
      val checked=gpu(spark,data,end,pools,reply).as[Result].collect()
      require(checked.groupBy(_.subject).size==24 && checked.exists(_.rank>0))
      require(checked.filter(_.rank>0).forall(_.reason.contains(",rank,gpu")))
      println("VERIFIED surrogate-only candidate exchange, restored identities and GPU result alignment")
      capacity(spark,dir)
    }finally spark.stop()
  }

  private def capacity(spark:SparkSession,dir:Path):Unit={
    import spark.implicits._
    val size=104
    val data=(0 until size).map{i=>
      StudioRankSpec.Sample("s"+i,"u"+i,"m"+i,"g"+i%4,"train",i,i,i%2,1,Seq(i.toDouble))
    }.toDF().cache()
    val start=Node("tower","torch_two_tower","recall",100,100,false,1,0,Vector.empty)
    val fixture=spark.sparkContext.parallelize(0 until size,4).flatMap{u=>
      (1 to 100).map(i=>Result("u"+u,"m"+((u+i)%size),"TORCH_TWO_TOWER",i,-i.toDouble))
    }.toDF()
    val source=gpu(spark,data,start,None,fixture)
    val cfg=StudioRankSpec.config("rank_lr")
    cfg.get("params").asInstanceOf[com.fasterxml.jackson.databind.node.ObjectNode].put("pool",100)
    val model=dir.resolve("largeModel").toUri.toString
    StudioModels.train(spark,data,cfg,model)
    val ranker=Node("rankLR","rank_lr","rank",100,100,false,1,0,Vector(edge("tower",1)))
    val pool=prepare(spark,ranker,json.createObjectNode(),_=>source)
    val scored=cpu(spark,data,cfg,model,ranker,pool)
    val end=Node("gpuFinal","torch_deepfm","rerank",100,3,true,1,0,Vector(edge("rankLR",1)))
    val stats=json.createObjectNode()
    val ready=prepare(spark,end,stats,_=>scored)
    require(stats.get("cascade/candidates").asInt==size*100)
    val reply=exchange(spark,Files.createDirectory(dir.resolve("largeGPU")),end,ready,size,size)
    val out=gpu(spark,data,end,ready,reply).as[Result].collect()
    val grouped=out.groupBy(_.subject)
    require(grouped.size==size && grouped.values.forall(rs=>rs.size==3 && rs.map(_.item.drop(1).toInt%4).distinct.length==3))
    require(out.forall(_.reason=="TORCH_DEEPFM@tower,rankLR,gpuFinal"))
    println("VERIFIED 104 subjects x 100 scores, GPU fixture to Spark LR to GPU fixture, final group quota")
  }

  private def exchange(spark:SparkSession,dir:Path,n:Node,pools:Option[Pools],subjects:Int=24,articles:Int=20):DataFrame={
    def sha(file:Path)=MessageDigest.getInstance("SHA-256").digest(Files.readAllBytes(file)).map("%02x".format(_)).mkString
    val fs=FileSystem.getLocal(spark.sparkContext.hadoopConfiguration)
    val req=json.createObjectNode().put("attempt","a_"+"b"*32).put("rows",288)
    req.putObject("cascade")
    val cfg=req.putObject("config").put("algorithm",n.algorithm).put("effective_rows",288)
    cfg.putObject("params").put("top_k",3).put("pool",n.pool)
    cfg.putObject("gpu").put("device","fixture").put("version","1").put("code_digest","c"*64)
    val meta=json.createObjectNode().put("weights","1"*64).put("exchange","2"*64).put("code","c"*64)
    val keys=meta.putObject("keys")
    val users=keys.putArray("user").add("")
    val items=keys.putArray("item").add("")
    for(i<-0 until subjects)users.add("u"+i)
    for(i<-0 until articles)items.add("m"+i)
    Files.write(dir.resolve("torch.json"),json.writeValueAsBytes(meta))
    def save(name:String,bytes:Array[Byte]):Unit=if(name=="bridge"){
      val src=dir.resolve("candidates.jsonl.gz")
      val dst=dir.resolve("predictions.jsonl.gz")
      val digest=sha(src)
      require(new String(bytes,"UTF-8")=="2"*64+" "+"1"*64+" "+digest)
      val lines=scala.io.Source.fromInputStream(new GZIPInputStream(Files.newInputStream(src)),"UTF-8")
      val out=new GZIPOutputStream(Files.newOutputStream(dst))
      var count=0
      try lines.getLines().foreach{line=>
        val data=json.readTree(line)
        val user=data.get("subject").asText
        val keys=data.get("items").elements.asScala.map(_.asText).toVector
        require(data.size()==2 && user.matches("[0-9]+") && keys.nonEmpty && keys.forall(_.matches("[0-9]+")))
        keys.zipWithIndex.foreach{case(k,i)=>
          val row=json.createObjectNode().put("subject",user).put("item",k).put("score",1.0/(i+1))
            .put("rank",i+1).put("reason","TORCH_DEEPFM")
          out.write(json.writeValueAsBytes(row));out.write(10);count+=1
        }
      }finally{lines.close();out.close()}
      val receipt=json.createObjectNode().put("exchange","2"*64).put("weights","1"*64).put("code","c"*64)
        .put("attempt",req.get("attempt").asText).put("device","fixture").put("torch_version","1")
        .put("candidates",digest).put("output",sha(dst))
      receipt.putObject("metrics").put("predictions",count)
      Files.write(dir.resolve("torch-done.json"),json.writeValueAsBytes(receipt))
    }
    new StudioTorch(spark,fs,req,dir,save).predict(new HPath(dir.toUri),pools)
  }
}
