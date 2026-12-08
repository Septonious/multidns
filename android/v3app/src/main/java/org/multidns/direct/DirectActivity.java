package org.multidns.direct;

import android.app.Activity;
import android.os.Bundle;
import android.text.InputType;
import android.view.WindowManager;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.net.DatagramPacket;
import java.net.DatagramSocket;
import java.net.InetSocketAddress;
import java.net.SocketTimeoutException;
import java.security.SecureRandom;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Collections;
import java.util.Locale;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

public final class DirectActivity extends Activity {
    private final ExecutorService worker=Executors.newSingleThreadExecutor();
    private volatile DatagramSocket active;
    private volatile boolean closed, cancelled;
    private EditText host, port, user, key, count, size;
    private TextView status;
    private Button run, stop;

    private EditText field(LinearLayout form, String hint, String initial, int type) {
        EditText e=new EditText(this);
        e.setHint(hint); e.setText(initial); e.setSingleLine(true); e.setInputType(type);
        form.addView(e); return e;
    }

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        ScrollView scroll=new ScrollView(this);
        LinearLayout form=new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        int padding=(int)(20*getResources().getDisplayMetrics().density);
        form.setPadding(padding,padding,padding,padding);
        scroll.addView(form); setContentView(scroll);
        TextView title=new TextView(this);
        title.setText("MultiDNS · Rev3 UDP diagnostic"); title.setTextSize(22); form.addView(title);
        TextView info=new TextView(this);
        info.setText("Authorized fixed-service echo only. Authenticated, not encrypted. No VPN or DNS forwarding.");
        form.addView(info);
        host=field(form,"Server address","",InputType.TYPE_CLASS_TEXT);
        port=field(form,"UDP port","8443",InputType.TYPE_CLASS_NUMBER);
        user=field(form,"Eight-digit user ID","",InputType.TYPE_CLASS_NUMBER);
        key=field(form,"32 hexadecimal credential characters","",InputType.TYPE_CLASS_TEXT|InputType.TYPE_TEXT_VARIATION_PASSWORD);
        key.setSaveEnabled(false);
        count=field(form,"Probe count","30",InputType.TYPE_CLASS_NUMBER);
        size=field(form,"Payload bytes","64",InputType.TYPE_CLASS_NUMBER);
        run=new Button(this); run.setText("Run echo test"); form.addView(run);
        stop=new Button(this); stop.setText("Stop"); stop.setEnabled(false); form.addView(stop);
        status=new TextView(this); status.setText("Ready."); form.addView(status);
        run.setOnClickListener(v->start());
        stop.setOnClickListener(v->{cancelled=true; DatagramSocket s=active;if(s!=null)s.close();});
    }

    private void start() {
        final String endpoint=host.getText().toString().trim();
        final int p, u, n, payload;
        final byte[] secret;
        try {
            p=Integer.parseInt(port.getText().toString());
            u=PacketCodec.user(user.getText().toString());
            n=Integer.parseInt(count.getText().toString());
            payload=Integer.parseInt(size.getText().toString());
            if(endpoint.isEmpty()||p<1||p>65535||n<1||n>1000||payload<16||payload>1200)
                throw new IllegalArgumentException();
            secret=PacketCodec.credential(key.getText().toString());
        } catch(Exception e) {status.setText("Check endpoint, user, credential and probe settings.");return;}
        cancelled=false;run.setEnabled(false);stop.setEnabled(true);status.setText("Testing…");
        worker.submit(()->verify(endpoint,p,u,secret,n,payload));
    }

    private void update(String text, boolean finished) {
        runOnUiThread(()->{if(!closed){status.setText(text);if(finished){run.setEnabled(true);stop.setEnabled(false);}}});
    }

    private static double percentile(ArrayList<Double> values,int p) {
        return values.get((p*values.size()+99)/100-1);
    }

    private void verify(String host,int port,int user,byte[] secret,int count,int size) {
        int sent=0, failed=0, invalid=0, unmatched=0;
        ArrayList<Double> rtt=new ArrayList<>();
        SecureRandom random=new SecureRandom();
        long session; do{session=random.nextLong();}while(session==0);
        try(DatagramSocket socket=new DatagramSocket()) {
            active=socket;
            if(closed||cancelled)return;
            socket.connect(new InetSocketAddress(host,port));
            PacketCodec codec=new PacketCodec(secret);
            PacketCodec.Replay replay=new PacketCodec.Replay();
            byte[] rx=new byte[PacketCodec.HEADER+PacketCodec.MAX_PAYLOAD+1], payload=new byte[size];
            DatagramPacket reply=new DatagramPacket(rx,rx.length);
            for(int i=1;i<=count&&!closed&&!cancelled;i++) {
                random.nextBytes(payload);
                byte[] packet=codec.encode(user,session,i,System.currentTimeMillis()/1000,payload);
                long start=System.nanoTime(), deadline=start+1_000_000_000L;
                socket.send(new DatagramPacket(packet,packet.length));
                sent++;
                boolean received=false;
                while(!cancelled&&!closed) {
                    long left=deadline-System.nanoTime();if(left<=0)break;
                    socket.setSoTimeout((int)Math.max(1,(left+999999)/1000000));
                    reply.setLength(rx.length);
                    try{socket.receive(reply);}catch(SocketTimeoutException e){break;}
                    long seq=codec.verifyReply(rx,reply.getLength(),user,session,System.currentTimeMillis()/1000);
                    if(seq==0||!replay.accept(seq)){invalid++;continue;}
                    if(reply.getLength()!=PacketCodec.HEADER+size||
                        !Arrays.equals(payload,Arrays.copyOfRange(rx,PacketCodec.HEADER,reply.getLength()))){unmatched++;continue;}
                    rtt.add((System.nanoTime()-start)/1e6);received=true;break;
                }
                if(!received)failed++;
                update("Echo "+sent+"/"+count+" · delivered "+rtt.size(),false);
                if(i<count&&!cancelled)Thread.sleep(100);
            }
            Collections.sort(rtt);
            String result=String.format(Locale.ROOT,"Sent %d · delivered %d · failed %d\nInvalid/replayed %d · unmatched %d",sent,rtt.size(),failed,invalid,unmatched);
            if(!rtt.isEmpty())result+=String.format(Locale.ROOT,"\nLoss %.2f%%\nRTT p50 %.1f ms · p95 %.1f ms · p99 %.1f ms",100.0*(sent-rtt.size())/sent,percentile(rtt,50),percentile(rtt,95),percentile(rtt,99));
            update((cancelled?"Stopped.\n":"")+result,true);
        } catch(Exception e) {update(cancelled?"Stopped.":"UDP test failed. Check authorized endpoint and network.",true);}
        finally {active=null;Arrays.fill(secret,(byte)0);if(cancelled)update("Stopped. Delivered "+rtt.size()+" of "+sent,true);}
    }

    @Override protected void onDestroy() {
        closed=true;cancelled=true;
        DatagramSocket s=active;if(s!=null)s.close();
        worker.shutdownNow();super.onDestroy();
    }
}
