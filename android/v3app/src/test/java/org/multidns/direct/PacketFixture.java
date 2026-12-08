package org.multidns.direct;

import java.util.Arrays;

public final class PacketFixture {
    public static void main(String[] args) throws Exception {
        byte[] key=new byte[16];Arrays.fill(key,(byte)7);
        PacketCodec c=new PacketCodec(key);
        byte[] p=c.encode(12345678,2,1,1700000000L,new byte[]{1,2,3});
        StringBuilder hex=new StringBuilder();
        for(byte b:p)hex.append(String.format("%02x",b&255));
        if(!hex.toString().equals("00bc614e00000000000000026553f10000000001bd28fa5b5bce66e5010203"))
            throw new AssertionError("Go/Java packet mismatch");
        if(c.verifyReply(p,p.length,12345678,2,1700000000L)!=0)
            throw new AssertionError("request accepted as reply");
        PacketCodec.Replay w=new PacketCodec.Replay();
        for(long n:new long[]{1,3,2,70,69})if(!w.accept(n))throw new AssertionError("reorder");
        for(long n:new long[]{0,1,69,70})if(w.accept(n))throw new AssertionError("replay");
        System.out.println("Rev3 shared packet fixture passed");
    }
}
