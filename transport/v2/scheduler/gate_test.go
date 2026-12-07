package scheduler

import (
	"errors"
	"testing"
	"time"
)

func TestGlobalAndPerPathPacing(t *testing.T){
	limit:=Limits{Interval:10*time.Millisecond,InFlight:2,UpBytes:100,DownBytes:100}
	g,err:=New(limit,map[string]Limits{"a":limit,"b":limit});if err!=nil{t.Fatal(err)}
	now:=time.Unix(1,0);cost:=Cost{Up:40,Down:50}
	a,_,err:=g.TryAcquire(now,"a",cost);if err!=nil{t.Fatal(err)}
	if _,next,err:=g.TryAcquire(now,"b",cost);!errors.Is(err,ErrBusy)||!next.Equal(now.Add(10*time.Millisecond)){t.Fatalf("%v %v",next,err)}
	b,_,err:=g.TryAcquire(now.Add(10*time.Millisecond),"b",cost);if err!=nil{t.Fatal(err)}
	if _,_,err:=g.TryAcquire(now.Add(time.Second),"a",cost);!errors.Is(err,ErrBusy){t.Fatal(err)}
	if s:=g.Snapshot();s!=(Snapshot{2,80,100}){t.Fatal(s)}
	if err:=g.Complete(a);err!=nil{t.Fatal(err)}
	if err:=g.Complete(a);!errors.Is(err,ErrLease){t.Fatal(err)}
	if err:=g.Complete(b);err!=nil{t.Fatal(err)}
	if s:=g.Snapshot();s!=(Snapshot{}){t.Fatal(s)}
}

func TestIdleDoesNotCreateBurst(t *testing.T){
	l:=Limits{Interval:time.Second,InFlight:10,UpBytes:100,DownBytes:100}
	g,_:=New(l,map[string]Limits{"a":l})
	now:=time.Unix(1000,0)
	id,_,err:=g.TryAcquire(now,"a",Cost{1,1});if err!=nil{t.Fatal(err)}
	if err:=g.Complete(id);err!=nil{t.Fatal(err)}
	id,_,err=g.TryAcquire(now.Add(time.Hour),"a",Cost{1,1});if err!=nil{t.Fatal(err)}
	if err:=g.Complete(id);err!=nil{t.Fatal(err)}
	if _,_,err:=g.TryAcquire(now.Add(time.Hour),"a",Cost{1,1});!errors.Is(err,ErrBusy){t.Fatal(err)}
}

func TestCostAndPathBounds(t *testing.T){
	g,_:=New(Limits{time.Millisecond,10,100,100},map[string]Limits{"a":{time.Millisecond,1,50,50}})
	now:=time.Unix(1,0)
	for _,c:=range []Cost{{0,1},{1,-1},{51,1},{1,51}} {
		if _,_,err:=g.TryAcquire(now,"a",c);!errors.Is(err,ErrInvalid){t.Fatal(c,err)}
	}
	if _,_,err:=g.TryAcquire(now,"missing",Cost{1,1});!errors.Is(err,ErrInvalid){t.Fatal(err)}
	id,_,err:=g.TryAcquire(now,"a",Cost{20,20});if err!=nil{t.Fatal(err)}
	if _,_,err:=g.TryAcquire(now.Add(time.Second),"a",Cost{20,20});!errors.Is(err,ErrBusy){t.Fatal(err)}
	if err:=g.Complete(id);err!=nil{t.Fatal(err)}
}
