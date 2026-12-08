package org.multidns.app;

import android.app.Service;
import android.content.ContentValues;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.net.Uri;
import android.os.IBinder;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import mobile.Engine;
import mobile.Mobile;
import org.json.JSONObject;

public final class ScannerService extends Service {
  static volatile String state = "Idle";
  static volatile long scanned, working;
  static volatile boolean running;
  private static final Object DB_LOCK = new Object();
  private volatile Engine engine;
  private volatile boolean paused;

  private static SQLiteDatabase db(Context context) {
    SQLiteDatabase db = context.openOrCreateDatabase("scans.db", MODE_PRIVATE, null);
    db.execSQL(
        "CREATE TABLE IF NOT EXISTS results(endpoint TEXT PRIMARY KEY,txt INTEGER,ns INTEGER,"
            + "tunnel INTEGER,rtt INTEGER,json TEXT)");
    db.execSQL("CREATE INDEX IF NOT EXISTS results_all ON results(tunnel,rtt)");
    return db;
  }

  interface LineWriter {
    void write(String line) throws Exception;
  }

  static void writeExport(Context context, LineWriter writer) throws Exception {
    try (SQLiteDatabase db = db(context);
        Cursor rows =
            db.rawQuery(
                "SELECT endpoint FROM results WHERE tunnel=1 ORDER BY rtt,endpoint", null)) {
      while (rows.moveToNext()) {
        String endpoint = rows.getString(0);
        if (endpoint.endsWith(":53")) {
          endpoint = endpoint.substring(0, endpoint.length() - 3);
          if (endpoint.startsWith("[")) endpoint = endpoint.substring(1, endpoint.length() - 1);
        }
        writer.write(endpoint + "\n");
      }
    }
  }

  static java.util.List<String> bestNewResolvers(
      Context context, java.util.Set<String> existing, int limit) {
    java.util.List<String> selected = new java.util.ArrayList<>();
    synchronized (DB_LOCK) {
      try (SQLiteDatabase db = db(context);
          Cursor rows =
              db.rawQuery(
                  "SELECT endpoint FROM results WHERE tunnel=1 ORDER BY rtt,endpoint", null)) {
        while (existing.size() < limit && rows.moveToNext()) {
          String endpoint = rows.getString(0);
          if (existing.add(endpoint)) selected.add(endpoint);
        }
      }
    }
    return selected;
  }

  static String display(Context context) {
    StringBuilder output = new StringBuilder();
    synchronized (DB_LOCK) {
      try (SQLiteDatabase db = db(context);
          Cursor rows =
              db.rawQuery(
                  "SELECT endpoint,rtt,json FROM results WHERE tunnel=1 ORDER BY rtt,endpoint LIMIT"
                      + " 150",
                  null)) {
        while (rows.moveToNext()) {
          output.append(rows.getString(0)).append("  ·  ").append(rows.getLong(1)).append(" ms");
          JSONObject result = new JSONObject(rows.getString(2));
          String transport = result.optString("transport");
          if (!transport.isEmpty()) output.append("  ·  ").append(transport);
          output.append('\n');
        }
      } catch (org.json.JSONException e) {
        throw new IllegalStateException("Invalid stored scan result", e);
      }
    }
    return output.toString();
  }

  @Override
  public int onStartCommand(Intent intent, int flags, int id) {
    if (intent == null) return START_NOT_STICKY;
    if ("STOP".equals(intent.getAction())) {
      pause();
      return START_NOT_STICKY;
    }
    if (running) return START_NOT_STICKY;
    startForeground(2, TunnelService.notification(this, "MultiDNS resolver scan", 2));
    paused = false;
    running = true;
    state = "Preparing";
    new Thread(() -> runScan(intent), "multidns-scanner").start();
    return START_NOT_STICKY;
  }

  private void runScan(Intent intent) {
    File snapshot = null;
    try {
      String options = intent.getStringExtra("options");
      boolean resume = intent.getBooleanExtra("resume", false);
      snapshot = File.createTempFile("scan-targets-", ".txt", getCacheDir());
      MessageDigest digest = MessageDigest.getInstance("SHA-256");
      digest.update(options.getBytes(StandardCharsets.UTF_8));
      Uri source = intent.getData();
      try (InputStream input =
              source == null
                  ? openFileInput("scan-targets.txt")
                  : getContentResolver().openInputStream(source);
          OutputStream output = new FileOutputStream(snapshot)) {
        if (input == null) throw new IOException("Unable to open the target list");
        byte[] buffer = new byte[65536];
        int n;
        while (!paused && (n = input.read(buffer)) != -1) {
          output.write(buffer, 0, n);
          digest.update(buffer, 0, n);
        }
      }
      if (paused) {
        state = "Paused";
        return;
      }
      String fingerprint =
          android.util.Base64.encodeToString(digest.digest(), android.util.Base64.NO_WRAP);
      SharedPreferences prefs = getSharedPreferences("scan-progress", 0);
      if (resume && !fingerprint.equals(prefs.getString("fingerprint", ""))) {
        throw new IOException("Targets or settings changed. Start a new scan.");
      }
      JSONObject parsed = new JSONObject(options);
      parsed.put("resume_at", resume ? prefs.getLong("next", 0) : 0);
      Engine scan = Mobile.newEngine();
      engine = scan;
      if (paused) {
        state = "Paused";
        return;
      }
      state = "Scanning";
      try (ScanResults results = new ScanResults(prefs, fingerprint, resume)) {
        scan.scanFile(
            parsed.toString(),
            snapshot.getAbsolutePath(),
            fd -> {
              TunnelService vpn = TunnelService.instance;
              return vpn == null || vpn.protectFD((int) fd);
            },
            message -> {
              try {
                results.accept(new JSONObject(message), message);
              } catch (Exception e) {
                state = "Storage error: " + e.getMessage();
                scan.stopScan();
              }
            });
      }
      if (state.equals("Scanning")) {
        if (!paused) prefs.edit().putBoolean("complete", true).apply();
        state = paused ? "Paused" : "Completed";
      }
    } catch (Exception e) {
      if (!state.startsWith("Storage error"))
        state = paused ? "Paused" : "Scan failed: " + e.getMessage();
    } finally {
      if (snapshot != null) snapshot.delete();
      engine = null;
      new android.os.Handler(getMainLooper())
          .post(
              () -> {
                stopForeground(STOP_FOREGROUND_REMOVE);
                running = false;
                stopSelf();
              });
    }
  }

  private final class ScanResults implements AutoCloseable {
    private final SQLiteDatabase database = db(ScannerService.this);
    private final SharedPreferences prefs;
    private final String fingerprint;
    private final java.util.ArrayList<ContentValues> verified = new java.util.ArrayList<>();
    private boolean fresh;
    private long next, found, lastWrite;

    ScanResults(SharedPreferences prefs, String fingerprint, boolean resume) {
      this.prefs = prefs;
      this.fingerprint = fingerprint;
      fresh = !resume;
      next = resume ? prefs.getLong("next", 0) : 0;
      if (resume) {
        synchronized (DB_LOCK) {
          try (Cursor rows =
              database.rawQuery("SELECT COUNT(*) FROM results WHERE tunnel=1", null)) {
            if (rows.moveToFirst()) found = rows.getLong(0);
          }
        }
        scanned = next;
        working = found;
      }
    }

    void accept(JSONObject result, String json) throws Exception {
      if (result.getLong("index") != next) throw new IOException("Unexpected scan result index");
      if (result.optBoolean("tunnel")) {
        ContentValues values = new ContentValues();
        values.put("endpoint", result.getString("endpoint"));
        values.put("txt", 1);
        values.put("ns", result.optBoolean("ns_a") ? 1 : 0);
        values.put("tunnel", 1);
        values.put("rtt", result.getLong("rtt_ms"));
        values.put("json", json);
        verified.add(values);
      }
      next++;
      if (fresh
          || verified.size() >= 64
          || android.os.SystemClock.elapsedRealtime() - lastWrite >= 1000) flush();
      scanned = next;
      working = found + verified.size();
    }

    void flush() {
      if (fresh || !verified.isEmpty()) {
        synchronized (DB_LOCK) {
          database.beginTransaction();
          try {
            if (fresh) database.delete("results", null, null);
            for (ContentValues values : verified) {
              if (database.insertWithOnConflict(
                      "results", null, values, SQLiteDatabase.CONFLICT_IGNORE)
                  != -1) found++;
            }
            database.setTransactionSuccessful();
          } finally {
            database.endTransaction();
          }
        }
        verified.clear();
        fresh = false;
      }
      prefs
          .edit()
          .putString("fingerprint", fingerprint)
          .putLong("next", next)
          .putBoolean("complete", false)
          .apply();
      lastWrite = android.os.SystemClock.elapsedRealtime();
    }

    @Override
    public void close() {
      try {
        if (!fresh && !state.startsWith("Storage error")) flush();
      } finally {
        database.close();
      }
    }
  }

  private void pause() {
    paused = true;
    Engine scan = engine;
    if (scan != null) scan.stop();
  }

  @Override
  public void onDestroy() {
    pause();
    super.onDestroy();
  }

  @Override
  public IBinder onBind(Intent intent) {
    return null;
  }
}
