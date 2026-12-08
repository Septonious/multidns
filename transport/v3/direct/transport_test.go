package direct

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"io"
	"math/big"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func certificates(t testing.TB) (*tls.Config,*tls.Config) {
	t.Helper()
	now := time.Now()
	key, err := ecdsa.GenerateKey(elliptic.P256(),rand.Reader)
	if err != nil { t.Fatal(err) }
	ca := &x509.Certificate{SerialNumber:big.NewInt(1),Subject:pkix.Name{CommonName:"Fixture CA"},
		NotBefore:now.Add(-time.Hour),NotAfter:now.Add(time.Hour),IsCA:true,BasicConstraintsValid:true,
		KeyUsage:x509.KeyUsageCertSign|x509.KeyUsageDigitalSignature}
	der,err := x509.CreateCertificate(rand.Reader,ca,ca,&key.PublicKey,key)
	if err != nil { t.Fatal(err) }
	ca,err=x509.ParseCertificate(der);if err!=nil{t.Fatal(err)}
	pool:=x509.NewCertPool();pool.AddCert(ca)
	leaf:=func(serial int64,usage x509.ExtKeyUsage)tls.Certificate{
		k,err:=ecdsa.GenerateKey(elliptic.P256(),rand.Reader);if err!=nil{t.Fatal(err)}
		c:=&x509.Certificate{SerialNumber:big.NewInt(serial),Subject:pkix.Name{CommonName:"fixture.test"},
			DNSNames:[]string{"fixture.test"},NotBefore:now.Add(-time.Hour),NotAfter:now.Add(time.Hour),
			KeyUsage:x509.KeyUsageDigitalSignature,ExtKeyUsage:[]x509.ExtKeyUsage{usage}}
		d,err:=x509.CreateCertificate(rand.Reader,c,ca,&k.PublicKey,key);if err!=nil{t.Fatal(err)}
		return tls.Certificate{Certificate:[][]byte{d,der},PrivateKey:k}
	}
	return &tls.Config{Certificates:[]tls.Certificate{leaf(2,x509.ExtKeyUsageServerAuth)},ClientCAs:pool,ClientAuth:tls.RequireAndVerifyClientCert},
		&tls.Config{Certificates:[]tls.Certificate{leaf(3,x509.ExtKeyUsageClientAuth)},RootCAs:pool,ServerName:"fixture.test"}
}

func fixture(t testing.TB,limit int,handler func(context.Context,*tls.Conn)error)(string,*tls.Config,*Server,func()){
	t.Helper()
	serverCfg,clientCfg:=certificates(t)
	s,err:=NewServer(serverCfg,limit,handler);if err!=nil{t.Fatal(err)}
	l,err:=net.Listen("tcp","127.0.0.1:0");if err!=nil{t.Fatal(err)}
	ctx,cancel:=context.WithCancel(context.Background())
	done:=make(chan error,1)
	go func(){done<-s.Serve(ctx,l)}()
	var once sync.Once
	stop:=func(){once.Do(func(){cancel();select{case err:=<-done:if err!=nil{t.Error(err)};case <-time.After(5*time.Second):t.Error("server cleanup timed out")}})}
	t.Cleanup(stop)
	return l.Addr().String(),clientCfg,s,stop
}

func echo(_ context.Context,c *tls.Conn)error{
	_,err:=io.Copy(c,c)
	if err==nil{err=c.CloseWrite()}
	return err
}

func TestAuthenticationAndCancellation(t *testing.T){
	ep,cfg,s,stop:=fixture(t,8,echo)
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	bad:=cfg.Clone();bad.ServerName="wrong.test"
	if c,e:=Dial(ctx,ep,bad,nil);e==nil{c.Close();t.Fatal("wrong name accepted")}
	bad=cfg.Clone();bad.InsecureSkipVerify=true
	if c,e:=Dial(ctx,ep,bad,nil);e==nil{c.Close();t.Fatal("insecure configuration accepted")}
	a,e:=Dial(ctx,ep,cfg,nil);if e!=nil{t.Fatal(e)}
	b,e:=Dial(ctx,ep,cfg,nil);if e!=nil{a.Close();t.Fatal(e)}
	a.Close()
	defer b.Close()
	b.SetDeadline(time.Now().Add(time.Second))
	if _,e=b.Write([]byte("still alive"));e!=nil{t.Fatal(e)}
	p:=make([]byte,11);if _,e=io.ReadFull(b,p);e!=nil||string(p)!="still alive"{t.Fatal(string(p),e)}
	stop()
	if s.Snapshot().Active!=0{t.Fatal("connection leak",s.Snapshot())}
}

func TestConnectionAdmission(t *testing.T){
	ep,cfg,s,stop:=fixture(t,1,echo)
	ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
	a,e:=Dial(ctx,ep,cfg,nil);if e!=nil{t.Fatal(e)}
	defer a.Close()
	b,e:=Dial(ctx,ep,cfg,nil);if e==nil{b.Close();t.Fatal("excess connection admitted")}
	if s.Snapshot().Rejected==0{t.Fatal("rejection missing")}
	stop()
	if s.Snapshot().Active!=0{t.Fatal("connection leak")}
}

// Four concurrent full-duplex streams plus a separate interactive echo.
// This deliberately uses loopback only; it is not a cellular simulation.
func TestQualification(t *testing.T){
	var sink atomic.Uint64
	ep,cfg,s,stop:=fixture(t,16,func(_ context.Context,c *tls.Conn)error{
		buf:=make([]byte,16<<10)
		for{
			n,e:=c.Read(buf)
			if n>0{
				sink.Add(uint64(n))
				if n>1024{time.Sleep(time.Millisecond)}
				if _,err:=c.Write(buf[:n]);err!=nil{return err}
			}
			if e==io.EOF{return c.CloseWrite()}
			if e!=nil{return e}
		}
	})
	ctx,cancel:=context.WithTimeout(context.Background(),20*time.Second);defer cancel()
	const streams=4
	payload:=bytes.Repeat([]byte{0x41,0x27,0xd3,0x09},512<<10)
	conns:=make([]*tls.Conn,streams)
	for i:=range conns{
		c,e:=Dial(ctx,ep,cfg,nil);if e!=nil{t.Fatal(e)}
		defer c.Close();c.SetDeadline(time.Now().Add(15*time.Second));conns[i]=c
	}
	ping,e:=Dial(ctx,ep,cfg,nil);if e!=nil{t.Fatal(e)}
	defer ping.Close();ping.SetDeadline(time.Now().Add(15*time.Second))
	start:=time.Now()
	results:=make(chan error,streams)
	for _,c:=range conns{
		go func(c *tls.Conn){
			written:=make(chan error,1)
			go func(){_,e:=io.Copy(c,bytes.NewReader(payload));if e==nil{e=c.CloseWrite()};written<-e}()
			data,e:=io.ReadAll(io.LimitReader(c,int64(len(payload)+1)))
			if e!=nil{c.Close()}
			if w:=<-written;w!=nil&&e==nil{e=w}
			if e==nil&&!bytes.Equal(data,payload){e=fmt.Errorf("byte mismatch: %d",len(data))}
			results<-e
		}(c)
	}
	var total time.Duration
	var maxRTT time.Duration
	for i:=0;i<20;i++{
		at:=time.Now()
		if _,e=ping.Write([]byte{1});e!=nil{t.Fatal(e)}
		buf:=make([]byte,1)
		if _,e=io.ReadFull(ping,buf);e!=nil||buf[0]!=1{t.Fatal(e)}
		rtt:=time.Since(at);total+=rtt;if rtt>maxRTT{maxRTT=rtt}
		time.Sleep(5*time.Millisecond)
	}
	for i:=0;i<streams;i++{if e=<-results;e!=nil{t.Fatal(e)}}
	seconds:=time.Since(start).Seconds()
	mbps:=float64(len(payload)*streams)*8/seconds/1e6
	mean:=total/20
	if sink.Load()!=uint64(len(payload)*streams+20){t.Fatal("sink count",sink.Load())}
	t.Logf("loopback full-duplex %.3f Mbps each direction; mean echo %s, max %s; sink=%d",mbps,mean,maxRTT,sink.Load())
	if mbps<1.5||mean>=100*time.Millisecond{t.Fatal("loopback qualification failed")}
	stop()
	if s.Snapshot().Active!=0{t.Fatal("active connections after shutdown")}
}
