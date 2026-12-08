package scheduler

import "time"

type roundDecision uint8
const (
 roundHold roundDecision = iota
 roundHealthy
 roundPressure
)

// Experimental feedback, currently used only by the isolated loopback
// qualification. A reference is established with at most one exchange per
// path outstanding. Never reclassify sustained loaded RTT as a baseline;
// network or carrier changes invalidate the reference. Explicit operator
// queue and physical admission protections still apply.
type delayRounds struct {
 reference rttHistory
 samples,high int
 useful bool
 lastDecision time.Time
 decisions uint64
}
func(d *delayRounds)ready()bool{return d.reference.count>=8}
func(d *delayRounds)margin(policy time.Duration)time.Duration{
 if !d.ready(){return 0}
 median:=d.reference.quantile(50)
 spread:=d.reference.quantile(75)-d.reference.quantile(25)
 return min(policy,max(median/8,spread))
}
func(d *delayRounds)invalidate(at time.Time){
 d.samples=0;d.high=0;d.useful=false;d.lastDecision=at
}
func(d *delayRounds)observe(issued,now time.Time,rtt time.Duration,useful bool,policy time.Duration)roundDecision{
 if rtt<=0||(!d.lastDecision.IsZero()&&issued.Before(d.lastDecision)){return roundHold}
 if !d.ready(){d.reference.add(rtt);return roundHold}
 d.samples++
 if rtt>d.reference.quantile(50)+d.margin(policy){d.high++}
 d.useful=d.useful||useful
 if d.samples<4{return roundHold}
 decision:=roundHold
 if d.high>=3{decision=roundPressure}else if d.high<=1&&d.useful{decision=roundHealthy}
 d.decisions++;d.invalidate(now)
 return decision
}
