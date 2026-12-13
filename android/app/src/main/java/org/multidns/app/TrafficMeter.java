package org.multidns.app;

import java.util.Locale;
import org.json.JSONObject;

/** Session totals count delivered download and in-order acknowledged upload payload. */
final class TrafficMeter {
  private long at = -1, uploaded, downloaded, pending, lastChange;
  double uploadMbps, downloadMbps;

  void reset() {
    at = -1;
    uploaded = downloaded = pending = 0;
    uploadMbps = downloadMbps = 0;
  }

  void update(JSONObject sample, long now) {
    long timestamp = sample.optLong("sample_ms", now);
    long up = sample.optLong("uploaded"), down = sample.optLong("downloaded");
    if (timestamp == at && uploaded == up && downloaded == down) {
      // The service sleeps longer when the dashboard is hidden.
      if (now - lastChange > 2500) uploadMbps = downloadMbps = 0;
      return;
    }
    uploadMbps = downloadMbps = 0;
    if (at >= 0 && timestamp > at && up >= uploaded && down >= downloaded) {
      double perMs = 0.008 / (timestamp - at);
      uploadMbps = (up - uploaded) * perMs;
      downloadMbps = (down - downloaded) * perMs;
    }
    at = timestamp;
    uploaded = up;
    downloaded = down;
    pending = Math.max(0, sample.optLong("proxy_upload_pending_bytes"));
    lastChange = now;
  }

  String description() {
    String totals =
        String.format(
            Locale.US,
            "Session · %.1f MB received · %.1f MB acknowledged",
            downloaded / 1e6,
            uploaded / 1e6);
    if (pending == 0) return totals;
    return totals
        + String.format(Locale.US, "\nProxy upload pending · %,d kB", (pending + 999) / 1000);
  }
}
