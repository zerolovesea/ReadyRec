package org.readyrec.batch

import org.apache.spark.rdd.RDD
import scala.collection.mutable
import StudioRankMath._

/** Per-subject evaluation and scoring. All scanned catalogs are explicitly
  * bounded. No user × item or pair expansion is materialized as a shuffle. */
private[batch] object StudioRank {
  final val Blocks=8
  final case class Article(item:String,group:String,total:Int,pos:Int,x:Array[Double])
  final case class Edge(to:Int,similarity:Double)
  final case class Catalog(items:Array[Article],neighbors:Array[Array[Edge]]) {
    lazy val ids:Map[String,Int]=items.indices.map(i=>items(i).item->i).toMap
    lazy val popular:Array[Int]=items.indices.filter(i=>items(i).pos>0).toArray.sortBy(i=>(-items(i).pos,i))
    lazy val classes:Map[String,Array[Int]]=popular.groupBy(i=>items(i).group)
  }
  final case class Saved(width:Int,catalog:Catalog,linear:Option[Linear])
  final case class Result(subject:String,item:String,reason:String,rank:Int,score:Double)
  final case class History(earliest:Long,last:Long,versions:Map[String,Array[Article]]){
    def block(time:Long):Int=math.min(Blocks-1,math.max(0,
      ((time.toDouble-earliest.toDouble)*Blocks/(last.toDouble-earliest.toDouble+1)).toInt))
    def before(r:Event):Article=versions(r.item)(block(r.time))
  }

  /** Each update enters the first block strictly after its known time.
    * The last snapshot is used only after the training boundary. */
  private final class Totals(val item:String,val group:String,n:Int,d:Int) extends Serializable{
    val rows=new Array[Int](n)
    val pos=new Array[Int](n)
    val sum=Array.ofDim[Double](n,d)
    def add(r:Event,index:Int):Totals={
      require(group==r.group,"unstable item group")
      rows(index)+=1
      if(r.y==1)pos(index)+=1
      var j=0
      while(j<d){sum(index)(j)+=r.x(j);j+=1}
      this
    }
    def merge(b:Totals):Totals={
      require(group==b.group,"unstable item group")
      var i=0
      while(i<n){
        rows(i)+=b.rows(i)
        pos(i)+=b.pos(i)
        var j=0
        while(j<d){sum(i)(j)+=b.sum(i)(j);j+=1}
        i+=1
      }
      this
    }
    def versions:Array[Article]={
      var all=0;var positive=0
      val x=new Array[Double](d)
      Array.tabulate(n+1){i=>
        if(i>0){
          all+=rows(i-1);positive+=pos(i-1)
          var j=0
          while(j<d){x(j)+=sum(i-1)(j);j+=1}
        }
        val vector=x.map(_/math.max(all,1))
        require(vector.forall(finite),"item feature overflow")
        Article(item,group,all,positive,vector)
      }
    }
  }

  def index(groups:RDD[Array[Event]],width:Int,start:Long,end:Long,o:Options):(Catalog,History)={
    val supervised=o.trainable
    val d=if(supervised)width else 0
    val blocks=if(supervised)Blocks else 1
    val times=History(start,end,Map.empty)
    val table=groups.flatMap(_.iterator.filter(r=>r.fold==0 && r.w>0)).map(r=>(r.item,r))
      .combineByKey[Totals](
        (r:Event)=>new Totals(r.item,r.group,blocks,d).add(r,if(supervised)times.block(r.known)else 0),
        (acc:Totals,r:Event)=>acc.add(r,if(supervised)times.block(r.known)else 0),
        (a:Totals,b:Totals)=>a.merge(b))
      .mapValues(_.versions).take(4097)
    require(table.nonEmpty && table.length<=4096,"catalog budget exceeded")
    val items=table.sortBy(_._1).map(_._2.last)
    require(items.exists(_.pos>0),"no training positives")
    if(o.channels.contains("content"))require(items.exists(a=>a.pos>0 && a.group.nonEmpty),"missing content groups")
    val empty=Array.fill(items.length)(Array.empty[Edge])
    val cat=Catalog(items,empty)
    val fitted=if(o.channels.contains("itemcf"))cat.copy(neighbors=collaborative(groups,cat.ids)) else cat
    (fitted,times.copy(versions=table.toMap))
  }

  /** Up to 50 latest positive items per subject. A triangular Int matrix
    * bounds local storage and the reduced result is capped at 100 per seed. */
  private def collaborative(groups:RDD[Array[Event]],ids:Map[String,Int]):Array[Array[Edge]]={
    val n=ids.size
    val cells=n*(n+1)/2
    def slot(i:Int,j:Int):Int={val hi=math.max(i,j);hi*(hi+1)/2+math.min(i,j)}
    val counts=groups.mapPartitions{it=>
      val sums=new Array[Int](cells)
      it.foreach{rows=>
        val active=rows.reverseIterator.filter(r=>r.fold==0 && r.w>0 && r.y==1).take(50).map(r=>ids(r.item)).toArray
        var i=0
        while(i<active.length){
          var j=0
          while(j<=i){sums(slot(active(i),active(j)))+=1;j+=1}
          i+=1
        }
      }
      Iterator.single(sums)
    }.treeReduce((a,b)=>{var j=0;while(j<a.length){a(j)+=b(j);j+=1};a},depth=4)
    Array.tabulate(n){i=>
      (0 until n).iterator.filter(j=>j!=i && counts(slot(i,j))>0).map{j=>
        Edge(j,counts(slot(i,j))/math.sqrt(counts(slot(i,i)).toDouble*counts(slot(j,j))))
      }.toArray.sortBy(e=>(-e.similarity,e.to)).take(100)
    }
  }

  private final class Profile(d:Int){
    val seen=mutable.HashSet.empty[String]
    val seeds=mutable.ArrayBuffer.empty[String]
    val groups=mutable.Map.empty[String,Int]
    val pos=mutable.Map.empty[String,Int]
    val sum=new Array[Double](d)
    var n=0
    def add(r:Event):Unit=if(r.w>0){
      seen+=r.item
      n+=1
      groups(r.group)=groups.getOrElse(r.group,0)+1
      if(r.y==1){seeds+=r.item;pos(r.group)=pos.getOrElse(r.group,0)+1}
      var j=0
      while(j<d){sum(j)+=r.x(j);j+=1}
    }
    def x(article:Article):Array[Double]={
      val y=new Array[Double](5+3*d)
      val g=article.group
      y(0)=(seeds.size+1.0)/(n+2.0)
      y(1)=(article.pos+1.0)/(article.total+2.0)
      y(2)=(pos.getOrElse(g,0)+1.0)/(groups.getOrElse(g,0)+2.0)
      y(3)=math.log1p(article.total.toDouble)
      y(4)=math.log1p(groups.getOrElse(g,0).toDouble)
      var j=0
      while(j<d){
        val user=sum(j)/math.max(n,1)
        y(5+j)=user
        y(5+d+j)=article.x(j)
        y(5+2*d+j)=user*article.x(j)
        j+=1
      }
      y
    }
  }

  def rankingRows(groups:RDD[Array[Event]],history:History,width:Int):RDD[Point]={
    val reference=groups.sparkContext.broadcast(history)
    groups.flatMap{ events=>
      val train=events.filter(r=>r.fold==0 && r.w>0)
      val known=train.sortBy(r=>(r.known,r.time,r.id))
      val profile=new Profile(width)
      var i=0
      train.iterator.map{r=>
        while(i<known.length && known(i).known<r.time){profile.add(known(i));i+=1}
        Point(r.id,profile.x(reference.value.before(r)),r.y,r.w)
      }
    }
  }

  private def collaborativeScores(profile:Profile,cat:Catalog):mutable.Map[Int,Double]={
    val cf=mutable.Map.empty[Int,Double]
    profile.seeds.reverseIterator.take(50).zipWithIndex.foreach{case(seed,position)=>
      cat.ids.get(seed).foreach{idx=>
        cat.neighbors(idx).foreach{e=>
          if(!profile.seen(cat.items(e.to).item))cf(e.to)=cf.getOrElse(e.to,0.0)+e.similarity/(position+1)
        }
      }
    }
    cf
  }

  private def candidates(profile:Profile,model:Saved,o:Options):Array[(Int,Double)] = {
    val cat=model.catalog
    val scores=mutable.Map.empty[Int,Double]
    def eligible(i:Int):Boolean= !profile.seen(cat.items(i).item)
    def add(route:Iterator[(Int,Double)]):Unit={
      var n=0
      route.foreach{case(i,v)=>
        n+=1
        scores(i)=if(o.channels.length==1)v else scores.getOrElse(i,0.0)+1.0/(60+n)
      }
    }
    def best(entries:Iterator[(Int,Double)],limit:Int):Array[(Int,Double)]=
      entries.toArray.sortBy{case(i,v)=>(-v,i)}.take(limit)
    o.channels.foreach{
      case "popular" => add(cat.popular.iterator.filter(eligible).take(math.min(30,o.pool)).map(i=>i->cat.items(i).pos.toDouble))
      case "content" =>
        val cap=math.min(50,o.pool)
        val selected=profile.pos.iterator.filter(_._1.nonEmpty).flatMap{case(g,n)=>
          cat.classes.getOrElse(g,Array.empty[Int]).iterator.filter(eligible).take(cap)
            .map(i=>i->(n+1.0-1.0/(1.0+cat.items(i).pos)))
        }
        add(best(selected,cap).iterator)
      case "itemcf" =>
        add(best(collaborativeScores(profile,cat).iterator,o.pool).iterator)
      case _=>throw new IllegalArgumentException("invalid route")
    }
    val pool=best(scores.iterator,o.pool)
    val ranked=model.linear match{
      case Some(lr)=>best(pool.iterator.map{case(i,_)=>i->lr.score(profile.x(cat.items(i)))},o.pool)
      case None=>pool
    }
    val classes=mutable.Map.empty[String,Int]
    ranked.iterator.filter{case(i,_)=>
      val g=cat.items(i).group
      val n=classes.getOrElse(g,0)+1
      classes(g)=n
      g.isEmpty || n<=o.limit
    }.take(o.k).toArray
  }

  private def profile(events:Array[Event],model:Saved,before:Int):Profile={
    val p=new Profile(if(model.linear.isDefined)model.width else 0)
    events.foreach{r=>if(r.fold<before)p.add(r)}
    p
  }

  /** An absent pool means a recall source. An explicitly empty pool must
    * remain empty. No internal recall or backfill is run on downstream nodes. */
  def scorePool(events:Array[Event],model:Saved,o:Options,pool:Option[Vector[String]]):Vector[(String,Double)]={
    require(o.rec && o.algorithm!="hybrid" && events.forall(_.x.length==model.width))
    val p=profile(events,model,3)
    val cat=model.catalog
    pool match {
      case None=>
        candidates(p,model,o.copy(k=o.pool,limit=o.pool)).iterator.map{case(i,s)=>cat.items(i).item->s}.toVector
      case Some(items)=>
        val cf=if(o.algorithm=="itemcf")collaborativeScores(p,cat) else mutable.Map.empty[Int,Double]
        items.map{item=>
          require(!p.seen(item) && cat.ids.contains(item),"ineligible input candidate")
          val index=cat.ids(item)
          val a=cat.items(index)
          val score=model.linear match {
            case Some(ranker)=>ranker.score(p.x(a))
            case None=>o.algorithm match {
              case "popular"=>a.pos.toDouble
              case "content"=>
                val positives=p.pos.getOrElse(a.group,0)
                if(a.group.isEmpty || positives==0 || a.pos==0)0.0 else positives+1.0-1.0/(1.0+a.pos)
              case "itemcf"=>cf.getOrElse(index,0.0)
              case _=>throw new IllegalArgumentException("invalid cascade scorer")
            }
          }
          item->score
        }
    }
  }
  def predict(events:Array[Event],model:Saved,o:Options):Iterator[Result]={
    val user=events.head.user
    val ranked=candidates(profile(events,model,3),model,o)
    if(ranked.isEmpty)Iterator.single(Result(user,"","NO_CANDIDATE",0,0.0))
    else ranked.iterator.zipWithIndex.map{case((i,score),j)=>
      Result(user,model.catalog.items(i).item,o.algorithm.toUpperCase(java.util.Locale.ROOT),j+1,score)
    }
  }

  private final class Ranking extends Serializable{
    var n=0L
    var excluded=0L
    var recall=0.0
    var hr=0.0
    var mrr=0.0
    var ndcg=0.0
    var ap=0.0
    val seen=mutable.BitSet.empty
    def add(rows:Array[Event],fold:Int,m:Saved,o:Options):Unit={
      if(!rows.exists(r=>r.fold==fold && r.y==1 && r.w>0))return
      val p=profile(rows,m,fold)
      val targets=mutable.BitSet.empty
      rows.foreach{r=>
        if(r.fold==fold && r.w>0 && r.y==1){
          m.catalog.ids.get(r.item) match{
            case Some(i) if !p.seen(r.item)=> targets+=i
            case _=>excluded+=1
          }
        }
      }
      if(targets.isEmpty)return
      n+=1
      var hits=0
      var dcg=0.0
      var precision=0.0
      val result=candidates(p,m,o)
      result.indices.foreach{i=>
        val item=result(i)._1
        seen+=item
        if(targets(item)){
          if(hits==0){hr+=1;mrr+=1.0/(i+1)}
          hits+=1
          dcg+=1/math.log(i+2)
          precision+=hits.toDouble/(i+1)
        }
      }
      val achievable=math.min(targets.size,o.k)
      recall+=hits.toDouble/targets.size
      ap+=precision/achievable
      ndcg+=dcg/(0 until achievable).iterator.map(i=>1/math.log(i+2)).sum
    }
    def merge(rhs:Ranking):Ranking={
      n+=rhs.n;excluded+=rhs.excluded;recall+=rhs.recall;hr+=rhs.hr
      mrr+=rhs.mrr;ndcg+=rhs.ndcg;ap+=rhs.ap;seen++=rhs.seen
      this
    }
    def values(k:Int,items:Int):Map[String,Double]={
      val counts=Map("subjects"->n.toDouble,"excluded"->excluded.toDouble)
      if(n==0)counts else counts++Map(("recall@"+k)->(recall/n),("hr@"+k)->(hr/n),
        ("mrr@"+k)->(mrr/n),("ndcg@"+k)->(ndcg/n),("map@"+k)->(ap/n),"coverage"->(seen.size.toDouble/items))
    }
  }

  def evaluateRanking(groups:RDD[Array[Event]],m:Saved,o:Options):Map[String,Double]={
    val model=groups.sparkContext.broadcast(m)
    try{
      val result=groups.mapPartitions{it=>
        val a=new Ranking
        val b=new Ranking
        it.foreach{rows=>a.add(rows,1,model.value,o);b.add(rows,2,model.value,o)}
        Iterator.single(a->b)
      }.treeReduce((a,b)=>(a._1.merge(b._1),a._2.merge(b._2)))
      result._1.values(o.k,m.catalog.items.length).map{case(k,v)=>"valid/"+k->v}++
        result._2.values(o.k,m.catalog.items.length).map{case(k,v)=>"test/"+k->v}
    } finally model.unpersist(false)
  }
}
