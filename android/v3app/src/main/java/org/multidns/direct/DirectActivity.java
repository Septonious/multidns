package org.multidns.direct;

import android.app.Activity;
import android.content.Intent;
import android.os.Bundle;
import android.security.KeyChain;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import java.io.InputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.Principal;
import java.security.cert.Certificate;
import java.security.cert.CertificateFactory;
import java.security.cert.X509Certificate;
import java.util.Arrays;
import java.util.Collection;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import javax.net.ssl.SSLContext;
import javax.net.ssl.SSLParameters;
import javax.net.ssl.SSLSocket;
import javax.net.ssl.TrustManagerFactory;
import javax.net.ssl.X509KeyManager;

public final class DirectActivity extends Activity {
    private static final int PICK_CA = 9;
    private static final String ALPN = "multidns-direct/3";
    private final ExecutorService worker = Executors.newSingleThreadExecutor();
    private volatile Socket active;
    private volatile boolean closed;
    private Collection<? extends Certificate> authorities;
    private EditText host, port;
    private TextView status;
    private Button run;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        ScrollView scroll = new ScrollView(this);
        LinearLayout form = new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        int padding = (int)(20 * getResources().getDisplayMetrics().density);
        form.setPadding(padding, padding, padding, padding);
        scroll.addView(form);
        setContentView(scroll);
        TextView title = new TextView(this);
        title.setText("MultiDNS Direct · v3 development candidate");
        title.setTextSize(22);
        form.addView(title);
        TextView explanation = new TextView(this);
        explanation.setText("Controlled direct TLS echo service only. No VPN or DNS tunnel. Install a client identity in Android KeyChain, then select the server CA.");
        form.addView(explanation);
        host = new EditText(this);
        host.setHint("Verified service hostname");
        host.setSingleLine(true);
        form.addView(host);
        port = new EditText(this);
        port.setHint("TLS port");
        port.setInputType(android.text.InputType.TYPE_CLASS_NUMBER);
        port.setText("8443");
        form.addView(port);
        Button ca = new Button(this);
        ca.setText("Select server CA certificate");
        ca.setOnClickListener(v -> {
            Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
            intent.addCategory(Intent.CATEGORY_OPENABLE);
            intent.setType("*/*");
            startActivityForResult(intent, PICK_CA);
        });
        form.addView(ca);
        run = new Button(this);
        run.setText("Verify direct echo");
        run.setOnClickListener(v -> selectIdentity());
        form.addView(run);
        status = new TextView(this);
        status.setText("Select the server CA to begin.");
        form.addView(status);
    }

    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (request != PICK_CA || result != RESULT_OK || data == null || data.getData() == null) return;
        try (InputStream input = getContentResolver().openInputStream(data.getData())) {
            if (input == null) throw new IllegalArgumentException("Cannot read certificate");
            Collection<? extends Certificate> parsed = CertificateFactory.getInstance("X.509").generateCertificates(input);
            if (parsed.isEmpty() || parsed.size() > 32) throw new IllegalArgumentException("Select 1–32 CA certificates");
            for (Certificate cert : parsed) {
                if (!(cert instanceof X509Certificate) || ((X509Certificate)cert).getBasicConstraints() < 0)
                    throw new IllegalArgumentException("Expected CA certificate");
            }
            authorities = parsed;
            status.setText("CA selected. Ready for client identity selection.");
        } catch (Exception ex) {
            authorities = null;
            status.setText("Certificate error: " + ex.getMessage());
        }
    }

    private void selectIdentity() {
        final String endpoint = host.getText().toString().trim();
        final int servicePort;
        try {
            servicePort = Integer.parseInt(port.getText().toString());
            if (endpoint.isEmpty() || servicePort < 1 || servicePort > 65535 || authorities == null)
                throw new IllegalArgumentException("Hostname, port and CA required");
        } catch (Exception ex) {
            status.setText("Enter a valid hostname, port and server CA.");
            return;
        }
        final Collection<? extends Certificate> roots = authorities;
        run.setEnabled(false);
        KeyChain.choosePrivateKeyAlias(this, alias -> {
            if (closed) return;
            if (alias == null) {
                show("No client identity selected.");
                return;
            }
            try { worker.submit(() -> verify(endpoint, servicePort, alias, roots)); }
            catch (java.util.concurrent.RejectedExecutionException ignored) { }
        }, null, null, endpoint, servicePort, null);
    }

    private void show(String text) {
        runOnUiThread(() -> {
            if (!closed) {
                status.setText(text);
                run.setEnabled(true);
            }
        });
    }

    private void verify(String hostname, int servicePort, String alias, Collection<? extends Certificate> roots) {
        try {
            PrivateKey key = KeyChain.getPrivateKey(this, alias);
            X509Certificate[] chain = KeyChain.getCertificateChain(this, alias);
            if (key == null || chain == null || chain.length == 0) throw new IllegalStateException("Client identity unavailable");
            KeyStore trust = KeyStore.getInstance(KeyStore.getDefaultType());
            trust.load(null, null);
            int i = 0;
            for (Certificate cert : roots) trust.setCertificateEntry("ca-" + i++, cert);
            TrustManagerFactory tm = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
            tm.init(trust);
            SSLContext tls = SSLContext.getInstance("TLS");
            tls.init(new javax.net.ssl.KeyManager[]{new Identity(alias, key, chain)}, tm.getTrustManagers(), null);
            try (Socket raw = new Socket()) {
                active = raw;
                if (closed) return;
                raw.connect(new InetSocketAddress(hostname, servicePort), 5000);
                raw.setSoTimeout(5000);
                try (SSLSocket stream = (SSLSocket)tls.getSocketFactory().createSocket(raw, hostname, servicePort, true)) {
                    SSLParameters params = stream.getSSLParameters();
                    params.setEndpointIdentificationAlgorithm("HTTPS");
                    params.setProtocols(new String[]{"TLSv1.3"});
                    params.setApplicationProtocols(new String[]{ALPN});
                    stream.setSSLParameters(params);
                    stream.startHandshake();
                    if (!ALPN.equals(stream.getApplicationProtocol())) throw new IllegalStateException("Protocol mismatch");
                    byte[] sent = new byte[4096];
                    new java.security.SecureRandom().nextBytes(sent);
                    byte[] received = new byte[sent.length];
                    long start = System.nanoTime();
                    stream.getOutputStream().write(sent);
                    stream.getOutputStream().flush();
                    int offset = 0;
                    while (offset < received.length) {
                        int n = stream.getInputStream().read(received, offset, received.length - offset);
                        if (n < 0) throw new java.io.EOFException("Short echo");
                        offset += n;
                    }
                    if (!Arrays.equals(sent, received)) throw new IllegalStateException("Echo mismatch");
                    show("Verified " + sent.length + " bytes; application echo " + ((System.nanoTime() - start) / 1_000_000) + " ms.");
                }
            }
        } catch (Exception ex) {
            show("Verification failed: " + ex.getMessage());
        } finally { active = null; }
    }

    @Override protected void onDestroy() {
        closed = true;
        Socket socket = active;
        if (socket != null) try { socket.close(); } catch (java.io.IOException ignored) { }
        worker.shutdownNow();
        super.onDestroy();
    }

    private static final class Identity implements X509KeyManager {
        private final String alias;
        private final PrivateKey key;
        private final X509Certificate[] chain;
        Identity(String alias, PrivateKey key, X509Certificate[] chain) {
            this.alias = alias; this.key = key; this.chain = chain.clone();
        }
        @Override public String[] getClientAliases(String type, Principal[] issuers) {
            return type.equalsIgnoreCase(key.getAlgorithm()) ? new String[]{alias} : null;
        }
        @Override public String chooseClientAlias(String[] types, Principal[] issuers, Socket socket) {
            if (types != null) for (String type : types) if (getClientAliases(type, issuers) != null) return alias;
            return null;
        }
        @Override public String[] getServerAliases(String type, Principal[] issuers) { return null; }
        @Override public String chooseServerAlias(String type, Principal[] issuers, Socket socket) { return null; }
        @Override public X509Certificate[] getCertificateChain(String requested) { return alias.equals(requested) ? chain.clone() : null; }
        @Override public PrivateKey getPrivateKey(String requested) { return alias.equals(requested) ? key : null; }
    }
}
