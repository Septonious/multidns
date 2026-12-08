package scheduler

import (
	"fmt"
	"math"
	"sort"
	"sync"
	"time"
)

type PathConfig struct {
	Endpoint string
	MTU int
	Transport string
	MaxFlight int
}
type Config struct {
	MaxQPS, PathQPS int
	MaxFlight int
	UpWireBPS,DownWireBPS int
	QueueTarget time.Duration // operator queue protection bound, not an absolute RTT
 ExchangeTimeout time.Duration // explicit upper bound on one physical attempt
	MeasuredStartup bool // Rev3 only; hard limits are unchanged
 RoundFeedback bool // experimental; selected only by isolated qualification
	Paths []PathConfig
}
type path struct {
	config PathConfig
	network string
	rate float64
	flight int
	next,cooldown,lastTune,lastSample,lastIssue time.Time
 lastIssueKind string
	minRTT,srtt,variation,lastRTT time.Duration
 recentRTT rttHistory
 round delayRounds
 lastSuccess time.Time
 atFloorDelay,atFloorLoss uint64
	consecutive int
	startupGood int
	startupDone bool
	queries,replies,failures,lossCuts,delayCuts,recoveries,abandoned uint64
	upWire,downWire uint64
}
type Admission struct {
	ID uint64
	Endpoint,Network string
	MTU int
	RTO time.Duration
	generation uint64
	foreground bool
 issuedAt time.Time
}
type Observation struct {
	Success,Useful,PathUseful,Truncated,Skipped,Abandoned bool
	RTT time.Duration
	UpWire,DownWire int
}
type PathSnapshot struct {
	Endpoint string `json:"endpoint"`
	Transport string `json:"transport"`
	Reachable bool `json:"reachable"`
	State string `json:"state"`
	Status string `json:"status"`
	RTTMS float64 `json:"rtt_ms"`
	MinRTTMS float64 `json:"min_rtt_ms"`
	QueueMS float64 `json:"queue_ms"`
	Rate float64 `json:"rate_qps"`
	Capacity int `json:"capacity"`
	InFlight int `json:"in_flight"`
	MTU int `json:"mtu"`
	Queries uint64 `json:"queries"`
	Replies uint64 `json:"replies"`
	Failures uint64 `json:"timeouts_or_errors"`
 Abandoned uint64 `json:"abandoned_attempts"`
 SampleAgeMS int64 `json:"sample_age_ms"`
 LastRTTMS float64 `json:"last_rtt_ms"`
 RecentRTTMedianMS float64 `json:"recent_rtt_median_ms"`
 RecentRTTP95MS float64 `json:"recent_rtt_p95_ms"`
 RecentRTTMinMS float64 `json:"recent_rtt_min_ms"`
 RTTVariationMS float64 `json:"rtt_variation_ms"`
 RTTObservations int `json:"recent_rtt_samples"`
 FeedbackReferenceMS float64 `json:"feedback_reference_ms"`
 FeedbackMarginMS float64 `json:"feedback_margin_ms"`
 FeedbackRounds uint64 `json:"feedback_rounds"`
 FeedbackReferenceSamples int `json:"feedback_reference_samples"`
 RTOms float64 `json:"exchange_timeout_ms"`
 AtFloorDelay uint64 `json:"delay_events_at_rate_floor"`
 AtFloorLoss uint64 `json:"loss_events_at_rate_floor"`
 SuccessAgeMS int64 `json:"last_success_age_ms"`
	LossCuts uint64 `json:"capacity_loss_cuts"`
	DelayCuts uint64 `json:"capacity_delay_cuts"`
	Recoveries uint64 `json:"capacity_recoveries"`
	UpWire uint64 `json:"up_wire_bytes"`
	DownWire uint64 `json:"down_wire_bytes"`
}
type ControllerSnapshot struct {
	Rate float64 `json:"global_rate_qps"`
	MaximumQPS int `json:"global_max_qps"`
 PathRateSum float64 `json:"path_rate_sum_qps"`
 EffectiveRateUpperBound float64 `json:"effective_rate_upper_bound_qps"`
 PathsAtFloor int `json:"paths_at_rate_floor"`
 PathsInCooldown int `json:"paths_in_cooldown"`
	Capacity int `json:"global_capacity"`
	InFlight int `json:"global_in_flight"`
	UpInFlight int `json:"up_in_flight_bytes"`
	DownInFlight int `json:"down_in_flight_bytes"`
	SharedCuts uint64 `json:"shared_congestion_cuts"`
	PairFailures uint64 `json:"pair_failures"`
	Paths []PathSnapshot `json:"resolvers"`
}

// Controller is the single admission authority for one client session.
// The embedded Gate is the immutable hard-limit ledger. Adaptive measurements
// can only reduce or recover within those bounds.
type Controller struct {
	mu sync.Mutex
	config Config
	gate *Gate
	paths []*path
	byID map[string]*path
	active map[uint64]Admission
	rate float64
	next,lastTune,lastForeground time.Time
 lastSharedCut time.Time
	generation uint64
	sharedCuts uint64
	startupGood int
	startupDone bool
	failedPairs map[[2]string]time.Time
	pairFailures uint64
}

func intervalFor(rate float64)time.Duration{return time.Duration(float64(time.Second)/max(1,rate))}
func startPath(maxQPS int)float64{return min(float64(maxQPS),4)}
func startGlobal(c Config)float64{return min(float64(c.MaxQPS),float64(max(4,min(24,len(c.Paths)*4))))}
func NewController(c Config)(*Controller,error){
	if c.MaxQPS<1||c.MaxQPS>10000||c.PathQPS<1||c.PathQPS>1000||
		c.MaxFlight<1||c.MaxFlight>512||c.UpWireBPS<1024||c.DownWireBPS<1024||
		c.QueueTarget<5*time.Millisecond||c.QueueTarget>500*time.Millisecond||len(c.Paths)==0||len(c.Paths)>100{return nil,ErrInvalid}
	if c.ExchangeTimeout==0{c.ExchangeTimeout=2*time.Second}
 if c.ExchangeTimeout<100*time.Millisecond||c.ExchangeTimeout>30*time.Second{return nil,ErrInvalid}
 g:=&Controller{config:c,byID:map[string]*path{},active:map[uint64]Admission{},failedPairs:map[[2]string]time.Time{},rate:startGlobal(c)}
	hard:=map[string]Limits{}
	for _,cfg:=range c.Paths{
		if cfg.Endpoint==""||g.byID[cfg.Endpoint]!=nil||cfg.MTU<512||cfg.MTU>1232||
			cfg.MaxFlight<1||cfg.MaxFlight>64||cfg.Transport!=""&&cfg.Transport!="udp"&&cfg.Transport!="tcp"{return nil,ErrInvalid}
		network:=cfg.Transport;if network==""{network="udp"}
		p:=&path{config:cfg,network:network,rate:startPath(c.PathQPS)}
		g.paths=append(g.paths,p);g.byID[cfg.Endpoint]=p
		hard[cfg.Endpoint]=Limits{Interval:intervalFor(float64(c.PathQPS)),InFlight:cfg.MaxFlight,
			UpBytes:cfg.MaxFlight*360,DownBytes:cfg.MaxFlight*(cfg.MTU+64)}
	}
	var err error
	g.gate,err=New(Limits{Interval:intervalFor(float64(c.MaxQPS)),InFlight:c.MaxFlight,
		UpBytes:c.MaxFlight*360,DownBytes:c.MaxFlight*1296},hard)
	return g,err
}

func(p *path)window(target time.Duration)int{
	if p.network=="tcp"{return 1}
	base:=p.minRTT
	if base==0{base=75*time.Millisecond}
	w:=int(math.Ceil(p.rate*(base+target/2).Seconds()))
	return min(p.config.MaxFlight,max(1,w))
}
func(c *Controller)pathWindow(p *path)int{
 if c.config.RoundFeedback&&!p.round.ready(){return 1}
 return p.window(c.config.QueueTarget)
}
func(c *Controller)window()int{
	n:=0
	var maxRTT time.Duration
	for _,p:=range c.paths{
		n+=c.pathWindow(p);maxRTT=max(maxRTT,p.minRTT)
	}
	maxRTT=max(maxRTT,75*time.Millisecond)
	return min(c.config.MaxFlight,n,max(2,int(math.Ceil(c.rate*(maxRTT+c.config.QueueTarget/2).Seconds()))))
}
func(p *path)score()float64{
	rtt:=p.srtt;if rtt==0{rtt=75*time.Millisecond}
	return float64(rtt)+float64(p.flight)*float64(intervalFor(p.rate))
}
func(p *path)rto()time.Duration{
	if p.srtt==0{return 400*time.Millisecond}
	return min(2*time.Second,max(150*time.Millisecond,2*p.srtt+4*p.variation))
}
// The Rev3 deadline includes observed tail latency, bounded by the
// operator's exchange timeout. It does not relax admission or rate limits.
func(c *Controller)exchangeDeadline(p *path)time.Duration{
 if !c.config.MeasuredStartup{return p.rto()}
 if p.srtt==0{return c.config.ExchangeTimeout}
 return min(c.config.ExchangeTimeout,max(p.rto(),2*p.recentRTT.quantile(95)))
}
func earliest(a,b time.Time)time.Time{
	if a.IsZero()||(!b.IsZero()&&b.Before(a)){return b}
	return a
}
func latest(a,b time.Time)time.Time{if b.After(a){return b};return a}

// Try accounts for worst-case DNS wire sizes, including IP/transport overhead.
// Polls borrow unused foreground credit; active foreground traffic gets a
// bounded reserve. All physical exchanges, including probes, use this method.
func(c *Controller)Try(now time.Time,foreground bool)(Admission,time.Time,error){
	c.mu.Lock();defer c.mu.Unlock()
	if now.IsZero(){return Admission{},time.Time{},ErrInvalid}
	if foreground{c.lastForeground=now}
	if now.Before(c.next){return Admission{},c.next,ErrBusy}
	capacity:=c.window()
	if !foreground&&!c.lastForeground.IsZero()&&now.Sub(c.lastForeground)<150*time.Millisecond{
		capacity=max(1,capacity-max(1,capacity/4))
	}
	if len(c.active)>=capacity{return Admission{},time.Time{},ErrBusy}
	ready:=make([]*path,0,len(c.paths))
	var next time.Time
	for _,p:=range c.paths{
		w:=c.pathWindow(p)
		if p.flight>=w{continue}
		when:=latest(p.next,p.cooldown)
		if now.Before(when){next=earliest(next,when);continue}
		ready=append(ready,p)
	}
	sort.SliceStable(ready,func(i,j int)bool{
		a,b:=ready[i],ready[j]
		if a.lastSample.IsZero()!=b.lastSample.IsZero(){return a.lastSample.IsZero()}
		if a.score()==b.score(){return a.next.Before(b.next)}
		return a.score()<b.score()
	})
	for _,p:=range ready{
		up:=360;if !foreground{up=240}
		cost:=Cost{Up:up,Down:p.config.MTU+64}
		id,when,err:=c.gate.TryAcquire(now,p.config.Endpoint,cost)
		if err!=nil{
			if err!=ErrBusy{return Admission{},time.Time{},err}
			next=earliest(next,when);continue
		}
		a:=Admission{ID:id,Endpoint:p.config.Endpoint,Network:p.network,MTU:p.config.MTU,RTO:c.exchangeDeadline(p),
			generation:c.generation,foreground:foreground,issuedAt:now}
		c.active[id]=a;p.flight++;p.queries++
		p.next=now.Add(intervalFor(p.rate))
		// Never accumulate burst credit while idle. Enforce both directional
		// byte ceilings as well as the transaction-rate ceiling.
		d:=max(intervalFor(c.rate),
			time.Duration(float64(time.Second)*float64(cost.Up)/float64(c.config.UpWireBPS)),
			time.Duration(float64(time.Second)*float64(cost.Down)/float64(c.config.DownWireBPS)))
		c.next=now.Add(d)
		return a,time.Time{},nil
	}
	return Admission{},next,ErrBusy
}

func(c *Controller)Complete(id uint64,now time.Time,o Observation)error{
	c.mu.Lock();defer c.mu.Unlock()
	a,ok:=c.active[id];if !ok{return ErrLease}
	if err:=c.gate.Complete(id);err!=nil{return err}
	delete(c.active,id);p:=c.byID[a.Endpoint];p.flight--
	if o.Skipped{p.queries--;return nil}
	p.upWire+=uint64(max(0,o.UpWire));p.downWire+=uint64(max(0,o.DownWire))
	if o.Abandoned{p.abandoned++;return nil}
	if o.Success{p.replies++}else{p.failures++}
	// A physical completion always releases its credit. Stale network or
	// transport feedback must not mutate a newer measurement epoch.
	if a.generation!=c.generation||a.Network!=p.network{return nil}
	p.lastSample=now
	target:=c.config.QueueTarget
	if o.Success&&o.RTT>0{
		p.lastRTT=o.RTT
  p.lastSuccess=now
  p.recentRTT.add(o.RTT)
		wasDown:=p.consecutive>=3
		p.consecutive=0;p.cooldown=time.Time{}
		if wasDown{p.recoveries++}
		if p.minRTT==0||o.RTT<p.minRTT{p.minRTT=o.RTT}
		if p.srtt==0{p.srtt=o.RTT;p.variation=o.RTT/2}else{
			d:=p.srtt-o.RTT;if d<0{d=-d}
			p.variation=(3*p.variation+d)/4;p.srtt=(7*p.srtt+o.RTT)/8
		}
		if c.config.RoundFeedback {
   decision:=p.round.observe(a.issuedAt,now,o.RTT,o.Useful||o.PathUseful,target)
   switch decision {
   case roundPressure:
    p.startupDone=true
    p.lastIssue=now;p.lastIssueKind="delay"
    prior:=p.rate
    p.rate=max(1,p.rate*0.75)
    if p.rate<prior{p.delayCuts++;p.next=latest(p.next,now.Add(intervalFor(p.rate)))}else{p.atFloorDelay++}
    p.lastTune=now
   case roundHealthy:
    if now.Sub(p.lastTune)>=p.round.reference.quantile(50){
     p.rate=min(float64(c.config.PathQPS),p.rate+max(1,p.rate*0.15));p.lastTune=now
    }
   }
   // Global increases must also be supported by a completed healthy
   // round. Loss and correlated delay still retain the original protection.
   o.Useful=decision==roundHealthy&&o.Useful
   c.updateShared(now,o)
   return nil
  }
  bad:=p.srtt-p.minRTT>target||o.RTT-p.minRTT>2*target
  // Historical SRTT is still a hold on growth, but a newly arrived
  // below-target observation is not fresh evidence for another cut.
  freshDelay:=o.RTT-p.minRTT>target
  if bad && c.config.MeasuredStartup { p.startupDone=true; p.startupGood=0 }
  if bad&&freshDelay{
   p.lastIssue=now;p.lastIssueKind="delay"
   if now.Sub(p.lastTune)>=100*time.Millisecond{
				prior:=p.rate
    p.rate=max(1,p.rate*0.75)
    if p.rate<prior{p.delayCuts++}else{p.atFloorDelay++}
    p.lastTune=now
				p.next=latest(p.next,now.Add(intervalFor(p.rate)))
			}
		}else if !bad&&(o.Useful||o.PathUseful){
   fast:=c.config.MeasuredStartup&&!p.startupDone&&o.Useful&&o.RTT-p.minRTT<=target/2
   ceiling:=min(float64(c.config.PathQPS),16.0)
   if fast && p.rate<ceiling { p.startupGood++ }
   if fast && p.rate<ceiling && p.startupGood>=2 && now.Sub(p.lastTune)>=max(50*time.Millisecond,p.minRTT) {
    p.rate=min(ceiling,p.rate*2);p.lastTune=now;p.startupGood=0
   }else if now.Sub(p.lastTune)>=200*time.Millisecond{
    p.rate=min(float64(c.config.PathQPS),p.rate+max(1,p.rate*0.15));p.lastTune=now
   }
   if p.rate>=ceiling{p.startupDone=true;p.startupGood=0}
  }
	}else{
		p.consecutive++;p.lastIssue=now;p.lastIssueKind="loss"
  if c.config.RoundFeedback{p.round.invalidate(now)}
  p.startupDone=true;p.startupGood=0
		if now.Sub(p.lastTune)>=100*time.Millisecond||p.consecutive==1{
			prior:=p.rate
   p.rate=max(1,p.rate*0.65)
   if p.rate<prior{p.lossCuts++}else{p.atFloorLoss++}
   p.lastTune=now
			p.next=latest(p.next,now.Add(intervalFor(p.rate)))
		}
		if p.consecutive>=3{
			backoff:=time.Second*time.Duration(1<<min(5,p.consecutive-3))
			p.cooldown=latest(p.cooldown,now.Add(min(30*time.Second,backoff)))
		}
		// A confirmed truncated UDP response permits TCP compatibility
		// fallback. The path's hard caps and loss cooldown stay in force.
		if o.Truncated&&p.network=="udp"&&p.config.Transport!="udp"{
			p.network="tcp";p.minRTT=0;p.srtt=0;p.variation=0;p.recentRTT=rttHistory{};p.lastSuccess=time.Time{};p.round=delayRounds{}
		}
	}
 c.updateShared(now,o)
 return nil
}

// updateShared is called under the controller mutex. A correlated set of
// adverse observations may justify a reduction once. Old evidence still
// prevents growth during its hold window; it is not counted twice as a new
// congestion event. New correlated observations can trigger another cut.
func(c *Controller)updateShared(now time.Time,o Observation){
 recent,bad,fresh:=0,0,0
 for _,v:=range c.paths{
  if v.lastSample.IsZero()||now.Sub(v.lastSample)>time.Second{continue}
  recent++
  if !v.lastIssue.IsZero()&&now.Sub(v.lastIssue)<500*time.Millisecond{
   bad++
   if v.lastIssue.After(c.lastSharedCut){fresh++}
  }
 }
 correlated:=func(n int)bool{return n>0&&(len(c.paths)==1||recent>=2&&n*2>=recent&&n>=2)}
 shared:=correlated(bad)
 if shared { c.startupDone=true;c.startupGood=0 }
 if shared&&correlated(fresh)&&now.Sub(c.lastTune)>=200*time.Millisecond{
  prior:=c.rate
  c.rate=max(1,c.rate*0.7);if c.rate<prior{c.sharedCuts++};c.lastTune=now;c.lastSharedCut=now
  c.next=latest(c.next,now.Add(intervalFor(c.rate)))
 }else if !shared&&o.Success&&o.Useful{
  ceiling:=min(float64(c.config.MaxQPS),64.0)
  fast:=c.config.MeasuredStartup&&!c.startupDone&&c.rate<ceiling
  if fast{c.startupGood++}
  if fast&&c.startupGood>=3&&now.Sub(c.lastTune)>=100*time.Millisecond{
   c.rate=min(ceiling,c.rate*2);c.lastTune=now;c.startupGood=0
  }else if now.Sub(c.lastTune)>=200*time.Millisecond{
   c.rate=min(float64(c.config.MaxQPS),c.rate+max(2,c.rate*0.15));c.lastTune=now
  }
  if c.rate>=ceiling{c.startupDone=true;c.startupGood=0}
 }
}

// NetworkChanged retains physical leases and hard caps; old completions
// can no longer change the new network's congestion estimates.
func(c *Controller)NetworkChanged(){
	c.mu.Lock();defer c.mu.Unlock()
	c.generation++;c.rate=startGlobal(c.config);c.lastTune=time.Time{};c.lastSharedCut=time.Time{}
 c.startupDone=false;c.startupGood=0
	for _,p:=range c.paths{
		p.rate=startPath(c.config.PathQPS);p.minRTT=0;p.srtt=0;p.variation=0
		p.lastSample=time.Time{};p.lastIssue=time.Time{};p.lastTune=time.Time{};p.lastRTT=0;p.lastIssueKind=""
  p.recentRTT=rttHistory{};p.lastSuccess=time.Time{};p.round=delayRounds{}
		p.cooldown=time.Time{};p.consecutive=0;p.network=p.config.Transport
  p.startupDone=false;p.startupGood=0
		if p.network==""{p.network="udp"}
	}
}
func(c *Controller)Snapshot(now time.Time)ControllerSnapshot{
	c.mu.Lock();defer c.mu.Unlock()
	s:=c.gate.Snapshot()
	out:=ControllerSnapshot{Rate:c.rate,MaximumQPS:c.config.MaxQPS,Capacity:c.window(),
		InFlight:s.InFlight,UpInFlight:s.UpBytes,DownInFlight:s.DownBytes,SharedCuts:c.sharedCuts,PairFailures:c.pairFailures}
	for _,p:=range c.paths{
  if p.rate<=1{out.PathsAtFloor++}
  if now.Before(p.cooldown){out.PathsInCooldown++}else{out.PathRateSum+=p.rate}
		state,status:="yellow","Not sampled";reachable:=p.srtt>0&&p.consecutive<3
		if p.lastSample.IsZero()&&p.flight>0{status="Probing"}else if !p.lastSample.IsZero()&&!reachable{status="No authenticated reply"}
		if reachable{state,status="green","Ready"}
		if now.Before(p.cooldown){state,status="red","Cooldown"}else if p.consecutive>=3{
   state,status="yellow","Awaiting sample"
  }else if reachable&&now.Sub(p.lastSample)>3*time.Second&&p.flight==0{
   state,status="neutral","Sample stale"
  }else if reachable&&!p.lastIssue.IsZero()&&now.Sub(p.lastIssue)<time.Second{
   state="yellow";status="Recent delay";if p.lastIssueKind=="loss"{status="Recent loss"}
  }
		if state=="green"&&p.rate<=1&&!p.lastIssue.IsZero(){state,status="yellow","At rate floor"}
  if state=="green"&&p.flight>0{status="Active"}
		age:=int64(-1);if !p.lastSample.IsZero(){age=max(0,now.Sub(p.lastSample).Milliseconds())}
		successAge:=int64(-1);if !p.lastSuccess.IsZero(){successAge=max(0,now.Sub(p.lastSuccess).Milliseconds())}
  out.Paths=append(out.Paths,PathSnapshot{FeedbackReferenceMS:ms(p.round.reference.quantile(50)),FeedbackMarginMS:ms(p.round.margin(c.config.QueueTarget)),FeedbackRounds:p.round.decisions,FeedbackReferenceSamples:p.round.reference.count,RecentRTTMedianMS:ms(p.recentRTT.quantile(50)),RecentRTTP95MS:ms(p.recentRTT.quantile(95)),RecentRTTMinMS:ms(p.recentRTT.quantile(0)),RTTVariationMS:ms(p.variation),RTTObservations:p.recentRTT.count,RTOms:ms(c.exchangeDeadline(p)),AtFloorDelay:p.atFloorDelay,AtFloorLoss:p.atFloorLoss,SuccessAgeMS:successAge,Endpoint:p.config.Endpoint,Transport:p.network,Reachable:reachable,State:state,Status:status,
			RTTMS:float64(p.srtt)/float64(time.Millisecond),MinRTTMS:float64(p.minRTT)/float64(time.Millisecond),
			QueueMS:float64(max(0,p.srtt-p.minRTT))/float64(time.Millisecond),Rate:p.rate,Capacity:c.pathWindow(p),
			InFlight:p.flight,MTU:p.config.MTU,Queries:p.queries,Replies:p.replies,Failures:p.failures,Abandoned:p.abandoned,SampleAgeMS:age,LastRTTMS:float64(p.lastRTT)/float64(time.Millisecond),
			LossCuts:p.lossCuts,DelayCuts:p.delayCuts,Recoveries:p.recoveries,UpWire:p.upWire,DownWire:p.downWire})
	}
	// Upper bound, not measured goodput: path cooldown, wire pacing, and
 // configured aggregate pacing all constrain the next physical work.
 out.EffectiveRateUpperBound=min(out.Rate,out.PathRateSum,float64(c.config.UpWireBPS)/240,float64(c.config.DownWireBPS)/576)
 return out
}
func(c Config)String()string{return fmt.Sprintf("global %d qps, path %d qps, %d paths",c.MaxQPS,c.PathQPS,len(c.Paths))}

func pairKey(a,b string)[2]string{if a>b{a,b=b,a};return [2]string{a,b}}

// PairFailed does not reset path cooldowns or raise any pacing limits.
// Prefer a different pair after both attempts fail; no alternate is assumed
// to be healthy merely because it has not been used.
func(c *Controller)PairFailed(now time.Time,a,b string){
	c.mu.Lock();defer c.mu.Unlock()
	if a==b||c.byID[a]==nil||c.byID[b]==nil{return}
	c.failedPairs[pairKey(a,b)]=now.Add(5*time.Second);c.pairFailures++
}
func(c *Controller)TryRace(now time.Time,foreground bool,exclude [2]string)([]Admission,time.Time,error){
	c.mu.Lock()
	if now.IsZero(){c.mu.Unlock();return nil,time.Time{},ErrInvalid}
	if foreground{c.lastForeground=now}
	if now.Before(c.next){when:=c.next;c.mu.Unlock();return nil,when,ErrBusy}
	for k,t:=range c.failedPairs{if !now.Before(t){delete(c.failedPairs,k)}}
	capacity:=c.window()
	if !foreground&&!c.lastForeground.IsZero()&&now.Sub(c.lastForeground)<150*time.Millisecond{
		capacity=max(2,capacity-max(1,capacity/4))
	}
	var ready []*path
	var next time.Time
	for _,p:=range c.paths{
		if p.flight>=c.pathWindow(p){continue}
		when:=latest(p.next,p.cooldown)
		if now.Before(when){next=earliest(next,when);continue}
		ready=append(ready,p)
	}
	sort.SliceStable(ready,func(i,j int)bool{
		a,b:=ready[i],ready[j]
		if a.lastSample.IsZero()!=b.lastSample.IsZero(){return a.lastSample.IsZero()}
		// During recovery, prefer observed responsive partners.
		if exclude[0]!=""{
			ha:=a.srtt>0&&a.consecutive==0
			hb:=b.srtt>0&&b.consecutive==0
			if ha!=hb{return ha}
		}
		if a.score()==b.score(){return a.next.Before(b.next)}
		return a.score()<b.score()
	})
	if len(c.active)+2<=capacity{
		for i,a:=range ready{
			for _,b:=range ready[i+1:]{
				k:=pairKey(a.config.Endpoint,b.config.Endpoint)
				if _,bad:=c.failedPairs[k];bad||exclude[0]!=""&&k==pairKey(exclude[0],exclude[1]){continue}
				up:=360;if !foreground{up=240}
				ca,cb:=Cost{Up:up,Down:a.config.MTU+64},Cost{Up:up,Down:b.config.MTU+64}
				ids,when,e:=c.gate.TryPair(now,a.config.Endpoint,b.config.Endpoint,ca,cb)
				if e==ErrBusy{next=earliest(next,when);continue}
				if e!=nil{c.mu.Unlock();return nil,time.Time{},e}
				out:=make([]Admission,2)
				for j,p:=range []*path{a,b}{
					ad:=Admission{ID:ids[j],Endpoint:p.config.Endpoint,Network:p.network,MTU:p.config.MTU,RTO:c.exchangeDeadline(p),generation:c.generation,foreground:foreground,issuedAt:now}
					out[j]=ad;c.active[ad.ID]=ad;p.flight++;p.queries++;p.next=now.Add(intervalFor(p.rate))
				}
				d:=max(2*intervalFor(c.rate),time.Duration(float64(time.Second)*float64(ca.Up+cb.Up)/float64(c.config.UpWireBPS)),time.Duration(float64(time.Second)*float64(ca.Down+cb.Down)/float64(c.config.DownWireBPS)))
				c.next=now.Add(d);c.mu.Unlock();return out,time.Time{},nil
			}
		}
	}
	// A pair that is merely waiting for its pacing interval or physical
 // credit must not be reduced to a single request. Single-path operation
 // is reserved for a genuinely unavailable partner or an explicit limit.
 possible:=false
 if c.config.MaxFlight>=2 {
  for i,a:=range c.paths {
   if now.Before(a.cooldown){continue}
   for _,b:=range c.paths[i+1:] {
    if now.Before(b.cooldown){continue}
    k:=pairKey(a.config.Endpoint,b.config.Endpoint)
    if _,bad:=c.failedPairs[k];bad||exclude[0]!=""&&k==pairKey(exclude[0],exclude[1]){continue}
    possible=true
   }
  }
 }
 if possible {c.mu.Unlock();return nil,next,ErrBusy}
 c.mu.Unlock()
	a,when,e:=c.Try(now,foreground)
	if e!=nil{return nil,earliest(next,when),e}
	return []Admission{a},time.Time{},nil
}

// InitialSamplesPending requests at most one initial observation per path
// per network epoch. These exchanges go through the ordinary physical gate.
func(c *Controller)InitialSamplesPending()bool{
 c.mu.Lock();defer c.mu.Unlock()
 for _,p:=range c.paths{if p.lastSample.IsZero()&&p.flight==0{return true}}
 return false
}
