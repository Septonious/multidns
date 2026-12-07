package session

import (
	"bytes"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	b:=encodeFrame(nil,frame{kind:ackFrame,id:7,offset:23,consumed:18,ranges:[]interval{{27,40},{50,70}}},false)
	b=encodeFrame(b,frame{kind:moreFrame},false)
	b=encodeFrame(b,frame{kind:dataFrame,id:3,offset:128,data:[]byte("hello")},true)
	got,e:=decodeFrames(b)
	if e!=nil||len(got)!=3||got[0].ranges[1]!=(interval{50,70})||got[1].kind!=moreFrame||!bytes.Equal(got[2].data,[]byte("hello")) {t.Fatal(got,e)}
	if len(encodeFrame(nil,frame{kind:dataFrame,id:1,data:[]byte("hello")},true))!=8 {t.Fatal("minimum data overhead")}
}

func TestMalformedFrames(t *testing.T){
	for _,b:=range [][]byte{{0},{dataFrame,0},{dataFrame,1,0,0},{ackFrame,1,1,2,0},{dataFrame|lastFrame,0x81,0,0,1},{datagramFrame|lastFrame,1,1,3,2,4}}{
		if _,e:=decodeFrames(b);e==nil{t.Fatalf("accepted %x",b)}
	}
}

func FuzzDecodeFrames(f *testing.F){
	f.Add([]byte{dataFrame|lastFrame,1,0,42})
	f.Add([]byte{ackFrame,1,0,0,0})
	f.Fuzz(func(t *testing.T,b []byte){_,_=decodeFrames(b)})
}
