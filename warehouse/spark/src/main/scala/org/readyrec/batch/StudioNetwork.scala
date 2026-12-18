package org.readyrec.batch

/** Numeric parameter layout shared by the optimizer, binary reader and scorer.
  * Dense layers are output-major with a leading bias per unit. An FM stores
  * its linear coefficients first, followed by one vector per latent factor. */
private[batch] final case class StudioNetwork(width:Int, hidden:Vector[Int], factors:Int) {
  require(width>=1 && width<=101 && hidden.length<=3 && hidden.forall(n=>n>=2 && n<=128))
  require(factors>=0 && factors<=16 && (hidden.isEmpty || factors==0))
  private val sizes=(width +: hidden :+ 1).toArray
  private val layers=sizes.length-1
  private val offsets=sizes.indices.dropRight(1).scanLeft(0)((n,i)=>n+(sizes(i)+1)*sizes(i+1)).toArray
  val count:Int=offsets.last+width*factors
  val bias:Array[Boolean]={
    val b=new Array[Boolean](count)
    for(i<-0 until layers; j<-0 until sizes(i+1)) b(offsets(i)+j*(sizes(i)+1))=true
    b
  }
  def initial(seed:Int):Array[Double]={
    val rnd=new java.util.Random(seed)
    val a=new Array[Double](count)
    if(hidden.nonEmpty) {
      for(i<-0 until layers){
        val limit=math.sqrt(6.0/(sizes(i)+sizes(i+1)))
        for(j<-offsets(i) until offsets(i+1) if !bias(j))a(j)=(2*rnd.nextDouble()-1)*limit
      }
    } else for(j<-width+1 until count)a(j)=0.05*rnd.nextGaussian()
    a
  }

  /** Workspace is private to one partition. No shared mutable state across rows
    * or concurrent prediction tasks. Gradients use d BCE / d logit = p - y. */
  final class Pass {
    private val activations=sizes.map(n=>new Array[Double](n))
    private val errors=sizes.map(n=>new Array[Double](n))
    private val dot=new Array[Double](factors)
    def forward(x:Array[Double],a:Array[Double]):Double={
      activations(0)=x
      var i=0
      while(i<layers){
        val prev=activations(i)
        val out=activations(i+1)
        var b=offsets(i)
        var u=0
        while(u<out.length){
          var v=a(b)
          var j=0
          while(j<prev.length){v+=prev(j)*a(b+1+j);j+=1}
          out(u)=if(i==layers-1)v else math.max(0.0,v)
          b+=prev.length+1
          u+=1
        }
        i+=1
      }
      var logit=activations(layers)(0)
      var k=0
      while(k<factors){
        val b=width+1+k*width
        var sum=0.0
        var squares=0.0
        var j=0
        while(j<width){
          val v=a(b+j)*x(j)
          sum+=v;squares+=v*v;j+=1
        }
        dot(k)=sum
        logit+=0.5*(sum*sum-squares)
        k+=1
      }
      logit
    }
    def backward(delta:Double,a:Array[Double],g:Array[Double],intercept:Boolean):Unit={
      errors(layers)(0)=delta
      var i=layers-1
      while(i>=0){
        val prev=activations(i)
        if(i>0)java.util.Arrays.fill(errors(i),0.0)
        var b=offsets(i)
        var u=0
        while(u<sizes(i+1)){
          val v=errors(i+1)(u)
          if(intercept)g(b)+=v
          var j=0
          while(j<prev.length){
            g(b+1+j)+=prev(j)*v
            if(i>0 && prev(j)>0)errors(i)(j)+=a(b+1+j)*v
            j+=1
          }
          b+=prev.length+1
          u+=1
        }
        i-=1
      }
      var k=0
      while(k<factors){
        val b=width+1+k*width
        var j=0
        while(j<width){
          val v=activations(0)(j)
          g(b+j)+=delta*v*(dot(k)-v*a(b+j))
          j+=1
        }
        k+=1
      }
    }
  }
}
