package org.multidns.app;

import android.app.*;
import android.content.*;
import android.database.Cursor;
import android.database.sqlite.SQLiteDatabase;
import android.os.IBinder;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import mobile.Engine;
import mobile.Mobile;
import org.json.*;

public final class ScannerService extends Service {
  static volatile String state = "Idle";
  static volatile long scanned, working, total, responding;
  static volatile boolean running;
  static final ArrayList<String> recent = new ArrayList<>();
  private Engine engine;
  private long nextIndex;
  private final java.util.TreeSet<Long> completed = new java.util.TreeSet<>();
  private static final Object DB_LOCK = new Object();

  private static SQLiteDatabase db(Context c) {
    SQLiteDatabase db = c.openOrCreateDatabase("scans.db", MODE_PRIVATE, null);
    db.execSQL(
        "CREATE TABLE IF NOT EXISTS results(endpoint TEXT PRIMARY KEY,txt INTEGER,ns INTEGER,tunnel"
            + " INTEGER,rtt INTEGER,json TEXT)");
    db.execSQL("CREATE INDEX IF NOT EXISTS results_all ON results(tunnel,rtt)");
    db.execSQL("CREATE INDEX IF NOT EXISTS results_txt ON results(tunnel,txt,rtt)");
    db.execSQL("CREATE INDEX IF NOT EXISTS results_ns ON results(tunnel,ns,rtt)");
    db.execSQL("CREATE INDEX IF NOT EXISTS results_txt_ns ON results(tunnel,txt,ns,rtt)");
    return db;
  }

  static void clear(Context c) {
    synchronized (DB_LOCK) {
      try (SQLiteDatabase db = db(c)) {
        db.delete("results", null, null);
      }
    }
    scanned = 0;
    working = 0;
    responding = 0;
    synchronized (recent) {
      recent.clear();
    }
  }

  static final String[] CHECKS = {"NS", "TXT", "RND", "DPI", "EDNS", "NXD", "E2E"};

  static String status(JSONObject row, String name) {
    JSONObject caps = row.optJSONObject("capabilities");
    if (caps != null) {
      JSONObject check = caps.optJSONObject(name);
      return check == null ? "untested" : check.optString("status", "untested");
    }
    if ("E2E".equals(name)) return row.optBoolean("tunnel") ? "pass" : "fail";
    if ("NS".equals(name)) return row.optBoolean("ns_a") ? "pass" : "fail";
    return "untested";
  }

  static boolean matches(JSONObject row, String[] required, boolean requireTunnel) {
    if (requireTunnel && !row.optBoolean("tunnel")) return false;
    for (String check : required) if (!"pass".equals(status(row, check))) return false;
    return true;
  }

  static String export(Context c, String[] required, boolean tunnel, int limit)
      throws Exception {
    StringBuilder b = new StringBuilder();
    writeExport(c, required, tunnel, (s) -> {
      if (b.length() + s.length() > limit)
        throw new IOException("Result list is too large for clipboard; use Export list");
      b.append(s);
    });
    return b.toString();
  }

  interface LineWriter {
    void write(String s) throws Exception;
  }

  static void writeExport(Context c, String[] required, boolean tunnel, LineWriter writer)
      throws Exception {
    synchronized (DB_LOCK) {
      try (SQLiteDatabase db = db(c);
           Cursor cursor = db.rawQuery("SELECT endpoint,json FROM results ORDER BY CASE WHEN rtt>0 THEN rtt ELSE 999999 END ASC", null)) {
        while (cursor.moveToNext()) {
          JSONObject row;
          try { row = new JSONObject(cursor.getString(1)); } catch (JSONException ex) { continue; }
          if (!matches(row, required, tunnel) || !row.optBoolean("responding")) continue;
          String endpoint = cursor.getString(0);
          if (endpoint.endsWith(":53")) {
            endpoint = endpoint.substring(0, endpoint.length() - 3);
            if (endpoint.startsWith("[")) endpoint = endpoint.substring(1, endpoint.length() - 1);
          }
          writer.write(endpoint + "\n");
        }
      }
    }
  }

  static String display(Context c, String[] required) {
    StringBuilder b = new StringBuilder();
    synchronized (DB_LOCK) {
      try (SQLiteDatabase db = db(c);
           Cursor cursor = db.rawQuery("SELECT endpoint,rtt,json FROM results WHERE rtt>0 ORDER BY rtt ASC", null)) {
        int shown = 0;
        while (cursor.moveToNext() && shown < 150) {
          JSONObject row;
          try { row = new JSONObject(cursor.getString(2)); } catch (JSONException ex) { continue; }
          if (!matches(row, required, false)) continue;
          b.append(cursor.getString(0)).append("  ");
          long rtt = cursor.getLong(1);
          b.append(rtt > 0 ? rtt + " ms" : "RTT —");
          if (row.optBoolean("udp")) b.append(" UDP");
          if (row.optBoolean("tcp")) b.append(" TCP");
          b.append("\n");
          for (String name : CHECKS) {
            String state = status(row, name);
            b.append(name).append(" ").append("pass".equals(state) ? "✓" : "fail".equals(state) ? "✗" : "—").append("  ");
            if ("EDNS".equals(name)) {
              JSONObject caps = row.optJSONObject("capabilities");
              JSONObject edns = caps == null ? null : caps.optJSONObject("EDNS");
              if (edns != null && edns.optInt("txt_bytes") > 0) b.append(edns.optInt("txt_bytes")).append("B  ");
            }
          }
          if (row.has("error")) b.append("\n").append(row.optString("error"));
          b.append("\n\n");
          shown++;
        }
      }
    }
    return b.toString();
  }

  @Override
  public int onStartCommand(Intent intent, int flags, int id) {
    if (intent == null) return START_NOT_STICKY;
    if ("STOP".equals(intent.getAction())) {
      if (engine != null) engine.stop();
      return START_NOT_STICKY;
    }
    if (running) return START_NOT_STICKY;
    startForeground(2, TunnelService.notification(this, "MultiDNS resolver scan", 2));
    running = true;
    state = "Scanning";
    engine = Mobile.newEngine();
    String options = intent.getStringExtra("options");
    boolean resume = intent.getBooleanExtra("resume", false);
    android.content.SharedPreferences prefs = getSharedPreferences("scan-progress", 0);
    try {
      Mobile.validateScan(options);
      long validatedTotal = Mobile.scanTotal(options);
      JSONObject parsed = new JSONObject(options);
      String fingerprint =
          android.util.Base64.encodeToString(
              java.security.MessageDigest.getInstance("SHA-256")
                  .digest(options.getBytes(StandardCharsets.UTF_8)),
              android.util.Base64.NO_WRAP);
      if (resume && !fingerprint.equals(prefs.getString("fingerprint", "")))
        throw new Exception("Scan settings changed. Start a new scan instead.");
      nextIndex = resume ? prefs.getLong("next", 0) : 0;
      if (nextIndex < 0 || nextIndex > validatedTotal) throw new Exception("Invalid saved checkpoint");
      completed.clear();
      total = validatedTotal;
      parsed.put("resume_at", nextIndex);
      options = parsed.toString();
      prefs.edit().putString("fingerprint", fingerprint).putLong("next", nextIndex).apply();
    } catch (Exception e) {
      state = e.getMessage();
      running = false;
      stopSelf();
      return START_NOT_STICKY;
    }
    if (!resume) clear(this);
    else {
      synchronized (DB_LOCK) {
        try (SQLiteDatabase db = db(this);
             Cursor cursor = db.rawQuery("SELECT COUNT(*), COALESCE(SUM(tunnel),0), COALESCE(SUM(CASE WHEN rtt>0 THEN 1 ELSE 0 END),0) FROM results", null)) {
          if (cursor.moveToFirst()) { scanned = cursor.getLong(0); working = cursor.getLong(1); responding = cursor.getLong(2); }
        }
      }
    }
    final String scanOptions = options;
    new Thread(
            () -> {
              try {
                engine.scan(
                    scanOptions,
                    fd -> {
                      TunnelService vpn = TunnelService.instance;
                      return vpn == null || vpn.protectFD((int) fd);
                    },
                    message -> {
                      try {
                        JSONObject r = new JSONObject(message);
                        synchronized (DB_LOCK) {
                          try (SQLiteDatabase db = db(this)) {
                            boolean existed = false;
                            int previousTunnel = 0;
                            boolean previousResponding = false;
                            try (Cursor previous = db.rawQuery("SELECT tunnel,rtt FROM results WHERE endpoint=?", new String[] {r.getString("endpoint")})) {
                              if (previous.moveToFirst()) {
                                existed = true;
                                previousTunnel = previous.getInt(0);
                                previousResponding = previous.getLong(1) > 0;
                              }
                            }
                            ContentValues values = new ContentValues();
                            values.put("endpoint", r.getString("endpoint"));
                            values.put("txt", r.optBoolean("txt") ? 1 : 0);
                            values.put("ns", r.optBoolean("ns_a") ? 1 : 0);
                            values.put("tunnel", r.optBoolean("tunnel") ? 1 : 0);
                            values.put("rtt", r.optLong("rtt_ms"));
                            values.put("json", message);
                            if (db.insertWithOnConflict("results", null, values, SQLiteDatabase.CONFLICT_REPLACE) < 0)
                              throw new IOException("Result insert failed");
                            if (!existed) scanned++;
                            working += (r.optBoolean("tunnel") ? 1 : 0) - previousTunnel;
                            responding += (r.optLong("rtt_ms") > 0 ? 1 : 0) - (previousResponding ? 1 : 0);
                          }
                        }
                        synchronized (completed) {
                          long index = r.optLong("index");
                          completed.add(index);
                          while (completed.remove(nextIndex)) nextIndex++;
                          getSharedPreferences("scan-progress", 0)
                              .edit()
                              .putLong("next", nextIndex)
                              .apply();
                        }
                      } catch (Exception e) {
                        state = "Storage error: " + e.getMessage();
                        engine.stopScan();
                      }
                    });
                if (state.equals("Scanning")) state = "Completed";
              } catch (Exception e) {
                state = "Stopped: " + e.getMessage();
              } finally {
                running = false;
                stopSelf();
              }
            },
            "multidns-scanner")
        .start();
    return START_NOT_STICKY;
  }

  @Override
  public void onDestroy() {
    if (engine != null) engine.stop();
    super.onDestroy();
  }

  @Override
  public IBinder onBind(Intent intent) {
    return null;
  }
}
