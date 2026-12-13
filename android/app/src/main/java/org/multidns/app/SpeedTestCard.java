package org.multidns.app;

import android.content.Context;
import android.content.res.ColorStateList;
import android.view.Gravity;
import android.view.View;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ProgressBar;
import android.widget.TextView;
import android.widget.Toast;
import java.util.Locale;
import org.json.JSONException;
import org.json.JSONObject;

/** One session's independent test results. Transfers live in the VPN service. */
final class SpeedTestCard {
  private final LinearLayout card;
  private final Button download, upload;
  private final TextView message, downResult, upResult;
  private final ProgressBar progress;
  private String activeDirection = "";
  private String lastStatus;

  SpeedTestCard(LinearLayout card) {
    this.card = card;
    Context c = card.getContext();
    card.setVisibility(View.GONE);
    TextView title = Ui.label(c, "Speed test", 18, Ui.INK, true);
    Ui.icon(title, R.drawable.ic_pulse, Ui.GREEN);
    card.addView(title);
    TextView note =
        Ui.label(c, "Cloudflare · 16 MB per test plus tunnel overhead", 12, Ui.MUTED, false);
    note.setPadding(0, Ui.dp(c, 6), 0, Ui.dp(c, 12));
    card.addView(note);
    LinearLayout buttons = new LinearLayout(c);
    download = action("download");
    upload = action("upload");
    buttons.addView(download, new LinearLayout.LayoutParams(0, -2, 1));
    LinearLayout.LayoutParams second = new LinearLayout.LayoutParams(0, -2, 1);
    second.setMarginStart(Ui.dp(c, 8));
    buttons.addView(upload, second);
    card.addView(buttons);
    progress = new ProgressBar(c, null, android.R.attr.progressBarStyleHorizontal);
    progress.setMax(1000);
    card.addView(progress, new LinearLayout.LayoutParams(-1, Ui.dp(c, 14)));
    message = Ui.label(c, "", 13, Ui.MUTED, false);
    message.setAccessibilityLiveRegion(View.ACCESSIBILITY_LIVE_REGION_POLITE);
    card.addView(message);
    downResult = resultLine(Ui.GREEN);
    upResult = resultLine(Ui.PURPLE);
  }

  private Button action(String direction) {
    Button b = new Button(card.getContext());
    Ui.styleButton(b, false);
    int pad = Ui.dp(card.getContext(), 8);
    b.setPadding(pad, pad, pad, pad);
    b.setGravity(Gravity.CENTER);
    b.setTextSize(14);
    b.setCompoundDrawablePadding(Ui.dp(card.getContext(), 4));
    b.setOnClickListener(
        v -> {
          try {
            if (direction.equals(activeDirection)) TunnelService.cancelSpeedTest();
            else TunnelService.startSpeedTest(direction);
            refresh();
          } catch (Exception e) {
            Toast.makeText(card.getContext(), e.getMessage(), Toast.LENGTH_SHORT).show();
          }
        });
    return b;
  }

  private TextView resultLine(int color) {
    TextView t = Ui.label(card.getContext(), "", 14, color, true);
    t.setPadding(0, Ui.dp(card.getContext(), 10), 0, 0);
    card.addView(t);
    return t;
  }

  void refresh() {
    String status = TunnelService.speedTestStatus();
    if (status == null) {
      card.setVisibility(View.GONE);
      lastStatus = null;
      return;
    }
    if (status.equals(lastStatus)) return;
    try {
      render(new JSONObject(status));
      lastStatus = status;
    } catch (JSONException e) {
      card.setVisibility(View.GONE);
      lastStatus = null;
    }
  }

  private void label(
      Button b, String direction, String title, int icon, int color, boolean stopping) {
    boolean stop = direction.equals(activeDirection);
    boolean enabled = activeDirection.isEmpty() || stop && !stopping;
    b.setEnabled(enabled);
    b.setAlpha(enabled ? 1f : 0.45f);
    b.setText(stop ? "Stop" : title);
    b.setContentDescription(stop ? "Stop " + direction + " test" : "Test " + direction);
    int tint = stop ? Ui.RED : color;
    b.setTextColor(tint);
    Ui.icon(b, stop ? R.drawable.ic_stop : icon, tint);
    b.setCompoundDrawablePadding(Ui.dp(card.getContext(), 4));
    b.setBackground(Ui.ripple(card.getContext(), Ui.tint(tint), 12, 0));
  }

  void render(JSONObject status) {
    card.setVisibility(View.VISIBLE);
    JSONObject run = status.optJSONObject("active");
    activeDirection = run == null ? "" : run.optString("direction");
    boolean stopping = run != null && "stopping".equals(run.optString("state"));
    label(download, "download", "Download", R.drawable.ic_download, Ui.GREEN, stopping);
    label(upload, "upload", "Upload", R.drawable.ic_upload, Ui.PURPLE, stopping);
    progress.setVisibility(run == null ? View.GONE : View.VISIBLE);
    String text = status.optString("message");
    if (run != null) {
      boolean down = activeDirection.equals("download");
      int bytes = run.optInt("bytes");
      progress.setIndeterminate(bytes == 0);
      progress.setProgressTintList(ColorStateList.valueOf(down ? Ui.GREEN : Ui.PURPLE));
      progress.setProgress((int) (1000L * bytes / Math.max(1, run.optInt("total_bytes"))));
      String name = down ? "Download" : "Upload";
      if (stopping) text = "Stopping…";
      else if ("preparing".equals(run.optString("state"))) text = "Measuring idle tunnel latency…";
      else if (bytes == 0) text = name + " · Waiting for first transfer…";
      else
        text =
            String.format(
                Locale.US,
                "%s · %.2f Mbps · %d / %d MB",
                name,
                run.optDouble("mbps"),
                bytes / 1000000,
                run.optInt("total_bytes") / 1000000);
    }
    message.setVisibility(text.isEmpty() ? View.GONE : View.VISIBLE);
    message.setText(text);
    message.setTextColor(run == null ? Ui.YELLOW : Ui.MUTED);
    showResult(downResult, "Download", status.optJSONObject("download"));
    showResult(upResult, "Upload", status.optJSONObject("upload"));
  }

  private static void showResult(TextView line, String name, JSONObject result) {
    line.setVisibility(result == null ? View.GONE : View.VISIBLE);
    if (result == null) return;
    String title =
        String.format(
            Locale.US,
            "%s   %.2f Mbps  ·  %.1f s",
            name,
            result.optDouble("mbps"),
            result.optDouble("elapsed_s"));
    String latency =
        "Tunnel RTT   "
            + ms(result, "baseline_ms")
            + " idle  ·  "
            + ms(result, "loaded_p95_ms")
            + " p95";
    String jitter =
        result.optInt("loaded_probes") > 1
            ? String.format(Locale.US, "%.1f ms jitter", result.optDouble("jitter_ms", 0))
            : "Jitter unavailable";
    if (result.optInt("missed_probes") > 0)
      jitter += "  ·  " + result.optInt("missed_probes") + " missed";
    android.text.SpannableString s =
        new android.text.SpannableString(title + "\n" + latency + "\n" + jitter);
    s.setSpan(new android.text.style.ForegroundColorSpan(Ui.MUTED), title.length(), s.length(), 0);
    s.setSpan(new android.text.style.RelativeSizeSpan(0.88f), title.length(), s.length(), 0);
    line.setText(s);
  }

  private static String ms(JSONObject o, String key) {
    return o.has(key) ? Math.round(o.optDouble(key)) + " ms" : "—";
  }
}
