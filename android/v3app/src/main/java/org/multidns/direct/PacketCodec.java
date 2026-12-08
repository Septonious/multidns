package org.multidns.direct;

import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Arrays;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

final class PacketCodec {
    static final int HEADER = 28, MAX_PAYLOAD = 1200;
    private static final byte[] CONTEXT = "multidns-direct/3/udp".getBytes(StandardCharsets.US_ASCII);
    private final Mac mac;

    PacketCodec(byte[] credential) throws Exception {
        if (credential.length != 16 || Arrays.equals(credential, new byte[16]))
            throw new IllegalArgumentException("Invalid credential");
        Mac hkdf = Mac.getInstance("HmacSHA256");
        hkdf.init(new SecretKeySpec(new byte[32], "HmacSHA256"));
        byte[] prk = hkdf.doFinal(credential);
        hkdf.init(new SecretKeySpec(prk, "HmacSHA256"));
        hkdf.update("multidns-direct/3/udp/auth".getBytes(StandardCharsets.US_ASCII));
        byte[] key = hkdf.doFinal(new byte[]{1});
        mac = Mac.getInstance("HmacSHA256");
        mac.init(new SecretKeySpec(key, "HmacSHA256"));
        Arrays.fill(prk, (byte)0);
        Arrays.fill(key, (byte)0);
    }

    static int user(String text) {
        if (!text.matches("[1-9][0-9]{7}")) throw new IllegalArgumentException("Expected eight-digit user ID");
        return Integer.parseInt(text);
    }

    static byte[] credential(String text) {
        if (!text.matches("[0-9a-fA-F]{32}")) throw new IllegalArgumentException("Expected 32 hexadecimal characters");
        byte[] bytes = new byte[16];
        for (int i=0;i<bytes.length;i++) bytes[i]=(byte)Integer.parseInt(text.substring(2*i,2*i+2),16);
        if (Arrays.equals(bytes,new byte[16])) throw new IllegalArgumentException("Invalid credential");
        return bytes;
    }

    private byte[] tag(byte[] p, int n, int direction) {
        mac.reset();
        mac.update(CONTEXT);
        mac.update((byte)direction);
        mac.update(p,0,20);
        mac.update(p,HEADER,n-HEADER);
        return Arrays.copyOf(mac.doFinal(),8);
    }

    byte[] encode(int user, long session, long seq, long time, byte[] payload) {
        if (user<10000000 || user>99999999 || session==0 || seq<1 || seq>0xffffffffL ||
            time<0 || time>0xffffffffL || payload.length>MAX_PAYLOAD)
            throw new IllegalArgumentException("Invalid packet");
        byte[] p=new byte[HEADER+payload.length];
        ByteBuffer.wrap(p).putInt(user).putLong(session).putInt((int)time).putInt((int)seq);
        System.arraycopy(payload,0,p,HEADER,payload.length);
        System.arraycopy(tag(p,p.length,0),0,p,20,8);
        return p;
    }

    long verifyReply(byte[] p, int n, int user, long session, long now) {
        if(n<HEADER || n>HEADER+MAX_PAYLOAD || n>p.length) return 0;
        ByteBuffer b=ByteBuffer.wrap(p);
        if(b.getInt()!=user || b.getLong()!=session) return 0;
        long stamp=Integer.toUnsignedLong(b.getInt()), seq=Integer.toUnsignedLong(b.getInt());
        if(seq==0 || Math.abs(now-stamp)>15) return 0;
        if(!MessageDigest.isEqual(Arrays.copyOfRange(p,20,28),tag(p,n,1))) return 0;
        return seq;
    }

    static final class Replay {
        private long highest, bitmap;
        boolean accept(long seq) {
            if(seq<1 || seq>0xffffffffL) return false;
            if(seq>highest) {
                long delta=seq-highest;
                bitmap=delta>=64?1:(bitmap<<delta)|1;
                highest=seq;
                return true;
            }
            long delta=highest-seq;
            if(delta>=64 || (bitmap&(1L<<delta))!=0) return false;
            bitmap|=1L<<delta;
            return true;
        }
    }
}
