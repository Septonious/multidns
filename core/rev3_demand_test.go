package core
import "testing"
func TestRC7DemandIsMonotonic(t *testing.T){
 var d remoteDemand
 if !d.update(0,false)||!d.update(2,true)||d.update(1,false)||!d.more{t.Fatal(d)}
 if d.update(2,false)||!d.more{t.Fatal(d)}
 if !d.update(3,false)||d.more{t.Fatal(d)}
 if d.update(2,true)||d.more{t.Fatal(d)}
}
