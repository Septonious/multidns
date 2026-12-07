// Package scheduler starts the v2 physical-transaction admission model.
// It is a deterministic, bounded controller, not yet attached to DNS I/O.
package scheduler

import (
	"errors"
	"sync"
	"time"
)

var (
	ErrBusy=errors.New("physical admission unavailable")
	ErrInvalid=errors.New("invalid admission configuration or cost")
	ErrLease=errors.New("unknown or completed physical lease")
)

type Limits struct {
	Interval time.Duration
	InFlight int
	UpBytes int
	DownBytes int
}

type Cost struct { Up,Down int }
type usage struct {
	limits Limits
	next time.Time
	count,up,down int
}
type record struct {path string;cost Cost}

type Gate struct {
	mu sync.Mutex
	global usage
	paths map[string]*usage
	active map[uint64]record
	next uint64
}

func valid(l Limits)bool{return l.Interval>0&&l.InFlight>0&&l.UpBytes>0&&l.DownBytes>0}

func New(global Limits,paths map[string]Limits)(*Gate,error){
	if !valid(global)||len(paths)==0{return nil,ErrInvalid}
	g:=&Gate{global:usage{limits:global},paths:map[string]*usage{},active:map[uint64]record{}}
	for k,l:=range paths{
		if k==""||!valid(l){return nil,ErrInvalid}
		g.paths[k]=&usage{limits:l}
	}
	return g,nil
}

func fits(u *usage,c Cost)bool{
	return u.count<u.limits.InFlight&&c.Up<=u.limits.UpBytes-u.up&&c.Down<=u.limits.DownBytes-u.down
}

func reserve(u *usage,now time.Time,c Cost){
	u.count++;u.up+=c.Up;u.down+=c.Down
	// No credit accumulation during idle. One transaction at a time per interval.
	u.next=now.Add(u.limits.Interval)
}

// TryAcquire accounts for one real physical operation. The caller must not
// release its lease on logical cancellation while I/O is still outstanding.
// It returns the next time-based eligibility when blocked by the pacer, or zero
// when an in-flight completion is needed. All traffic classes use this gate.
func(g *Gate)TryAcquire(now time.Time,path string,c Cost)(uint64,time.Time,error){
	g.mu.Lock();defer g.mu.Unlock()
	p:=g.paths[path]
	if p==nil||now.IsZero()||c.Up<1||c.Down<0||c.Up>p.limits.UpBytes||c.Down>p.limits.DownBytes||
		c.Up>g.global.limits.UpBytes||c.Down>g.global.limits.DownBytes{return 0,time.Time{},ErrInvalid}
	if !fits(&g.global,c)||!fits(p,c){return 0,time.Time{},ErrBusy}
	next:=g.global.next
	if p.next.After(next){next=p.next}
	if now.Before(next){return 0,next,ErrBusy}
	if g.next==^uint64(0){return 0,time.Time{},ErrInvalid}
	g.next++
	reserve(&g.global,now,c);reserve(p,now,c)
	g.active[g.next]=record{path:path,cost:c}
	return g.next,time.Time{},nil
}

func release(u *usage,c Cost){u.count--;u.up-=c.Up;u.down-=c.Down}

// Complete is called only after physical I/O completion or confirmed abort.
func(g *Gate)Complete(id uint64)error{
	g.mu.Lock();defer g.mu.Unlock()
	r,ok:=g.active[id];if !ok{return ErrLease}
	delete(g.active,id)
	release(&g.global,r.cost);release(g.paths[r.path],r.cost)
	return nil
}

type Snapshot struct { InFlight,UpBytes,DownBytes int }
func(g *Gate)Snapshot()Snapshot{
	g.mu.Lock();defer g.mu.Unlock()
	return Snapshot{g.global.count,g.global.up,g.global.down}
}
