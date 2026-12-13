package org.multidns.app;

import static org.junit.Assert.*;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.view.View;
import android.view.ViewGroup;
import android.widget.TextView;
import java.io.File;
import java.io.FileOutputStream;
import java.lang.reflect.Field;
import java.lang.reflect.Method;
import java.time.Duration;
import mobile.Mobile;
import org.json.*;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.Robolectric;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.annotation.GraphicsMode;
import org.robolectric.annotation.Implementation;
import org.robolectric.annotation.Implements;
import org.robolectric.shadows.ShadowSystemClock;

@RunWith(RobolectricTestRunner.class)
@Config(
    sdk = 35,
    shadows = {AppUiTest.MobileShadow.class},
    instrumentedPackages = {"mobile"})
@GraphicsMode(GraphicsMode.Mode.NATIVE)
public class AppUiTest {
  @Implements(value = Mobile.class, isInAndroidSdk = false)
  public static class MobileShadow {
    @Implementation
    protected static void __staticInitializer__() {}

    @Implementation
    protected static String normalizeResolver(String endpoint) {
      return endpoint.contains(":") ? endpoint : endpoint + ":53";
    }
  }

  static void set(Object object, String name, Object value) throws Exception {
    Field f = object.getClass().getDeclaredField(name);
    f.setAccessible(true);
    f.set(object, value);
  }

  static Object get(Object object, String name) throws Exception {
    Field f = object.getClass().getDeclaredField(name);
    f.setAccessible(true);
    return f.get(object);
  }

  static void page(MainActivity activity, String name) throws Exception {
    Method m = MainActivity.class.getDeclaredMethod(name);
    m.setAccessible(true);
    m.invoke(activity);
  }

  static JSONObject profile() throws Exception {
    JSONArray groups = new JSONArray();
    for (int i = 0; i < 4; i++)
      groups.put(
          new JSONObject()
              .put("name", "Group " + (i + 1))
              .put(
                  "resolvers",
                  new JSONArray()
                      .put("192.0.2." + (i * 2 + 1) + ":53")
                      .put("192.0.2." + (i * 2 + 2) + ":53")));
    return new JSONObject()
        .put("name", "Atmoslink")
        .put("domain", "t.example.test")
        .put("protocol_version", 4)
        .put("client_id", "12345678")
        .put("key", "00112233445566778899aabbccddeeff")
        .put("groups", groups)
        .put("rules", new JSONArray())
        .put("default_action", "tunnel")
        .put("adaptive", true)
        .put("window", 8);
  }

  static void render(MainActivity activity, String name, int width, int height) throws Exception {
    View root = (View) get(activity, "root");
    root.measure(
        View.MeasureSpec.makeMeasureSpec(width, View.MeasureSpec.EXACTLY),
        View.MeasureSpec.makeMeasureSpec(height, View.MeasureSpec.EXACTLY));
    root.layout(0, 0, width, height);
    Bitmap bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888);
    root.draw(new Canvas(bitmap));
    File folder = new File(System.getProperty("multidns.screenshots", "build/reports/ui"));
    folder.mkdirs();
    try (FileOutputStream out = new FileOutputStream(new File(folder, name + ".png"))) {
      bitmap.compress(Bitmap.CompressFormat.PNG, 100, out);
    }
    bitmap.recycle();
    assertEquals(width, root.getWidth());
    assertTrue(
        "fixed header must remain visible",
        ((ViewGroup) root).getChildAt(0).getTop() >= root.getScrollY());
    for (Object item : (java.util.List<?>) get(activity, "navItems")) {
      View view = (View) item;
      assertTrue("navigation touch target", view.getHeight() >= 48);
    }
    for (Object label : (java.util.List<?>) get(activity, "navLabels")) {
      TextView view = (TextView) label;
      assertNotNull(view.getLayout());
      assertEquals(
          "navigation label clipped: " + view.getText(), 0, view.getLayout().getEllipsisCount(0));
    }
  }

  @Test
  public void independentSpeedTestsAt320dp() throws Exception {
    RuntimeEnvironment.setQualifiers("w320dp-h760dp-mdpi");
    var controller = Robolectric.buildActivity(MainActivity.class).setup();
    try {
      MainActivity activity = controller.get();
      page(activity, "servers");
      SpeedTestCard tests = (SpeedTestCard) get(activity, "speedCard");
      View card = (View) get(tests, "card");
      assertEquals(View.GONE, card.getVisibility());
      TextView down = (TextView) get(tests, "download");
      TextView up = (TextView) get(tests, "upload");
      TextView downResult = (TextView) get(tests, "downResult");
      TextView upResult = (TextView) get(tests, "upResult");
      JSONObject report = new JSONObject();
      tests.render(report);
      assertTrue(down.isEnabled() && up.isEnabled());
      JSONObject previous =
          new JSONObject()
              .put("mbps", 10.86)
              .put("elapsed_s", 11.79)
              .put("baseline_ms", 45)
              .put("loaded_p95_ms", 86)
              .put("loaded_probes", 21)
              .put("jitter_ms", 9);
      JSONObject active =
          new JSONObject()
              .put("state", "running")
              .put("direction", "upload")
              .put("bytes", 4000000)
              .put("total_bytes", 16000000)
              .put("mbps", 6.12);
      tests.render(report.put("download", previous).put("active", active));
      assertFalse(down.isEnabled());
      assertEquals("Stop", up.getText().toString());
      assertTrue(up.isEnabled());
      assertTrue(downResult.getText().toString().contains("10.86 Mbps"));
      assertEquals(View.GONE, upResult.getVisibility());
      assertTrue(((TextView) get(tests, "message")).getText().toString().contains("6.12 Mbps"));
      render(activity, "speed-upload", 320, 760);
      assertTrue(up.getWidth() > 0 && down.getWidth() > 0);
      assertTrue(up.getRight() <= ((View) up.getParent()).getWidth());
      tests.render(report.put("active", active.put("state", "stopping")));
      assertFalse(up.isEnabled());
      report.remove("active");
      tests.render(report.put("upload", new JSONObject(previous.toString()).put("mbps", 6.12)));
      assertTrue(up.isEnabled() && down.isEnabled());
      assertTrue(upResult.getText().toString().contains("6.12 Mbps"));
      assertTrue(downResult.getText().toString().contains("86 ms p95"));
      render(activity, "speed-results", 320, 760);
      tests.refresh();
      assertEquals(View.GONE, card.getVisibility());
    } finally {
      controller.pause().stop().destroy();
    }
  }

  @Test
  public void throughputSettings() throws Exception {
    RuntimeEnvironment.setQualifiers("w320dp-h740dp-mdpi");
    var controller = Robolectric.buildActivity(MainActivity.class).setup();
    MainActivity a = controller.get();
    try {
      View root = (View) get(a, "root");
      View settings = (View) get(a, "settingsButton");
      assertEquals(View.VISIBLE, settings.getVisibility());
      settings.performClick();
      render(a, "settings", 320, 740);
      android.widget.EditText down = (android.widget.EditText) findText(root, "15");
      assertNotNull(down);
      down.setText("25");
      android.widget.EditText up = (android.widget.EditText) findText(root, "15");
      for (String invalid : new String[] {"", "0", "101", "99999999999"}) {
        up.setText(invalid);
        findText(root, "Save limits").performClick();
        assertNotNull(up.getError());
        assertEquals(15, TunnelService.downloadLimit(a));
      }
      up.setText("7");
      findText(root, "Save limits").performClick();
      assertEquals(25, TunnelService.downloadLimit(a));
      assertEquals(7, TunnelService.uploadLimit(a));
      settings.performClick();
      assertNotNull(findText(root, "25"));
      assertNotNull(findText(root, "7"));
      findText(root, "Reset fields to 15 Mbps").performClick();
      assertEquals(7, TunnelService.uploadLimit(a));
      findText(root, "Save limits").performClick();
      assertEquals(15, TunnelService.downloadLimit(a));
      assertEquals(15, TunnelService.uploadLimit(a));
    } finally {
      controller.pause().stop().destroy();
    }
  }

  @Test
  public void screensAt360dp() throws Exception {
    RuntimeEnvironment.setQualifiers("w360dp-h800dp-mdpi");
    var controller = Robolectric.buildActivity(MainActivity.class).setup();
    MainActivity activity = controller.get();
    set(activity, "profiles", new JSONArray().put(profile()));
    set(activity, "selected", 0);
    for (String name : new String[] {"servers", "scanner", "routing", "diagnostics"}) {
      page(activity, name);
      render(activity, name, 360, 800);
    }
    Method edit = MainActivity.class.getDeclaredMethod("edit", int.class);
    edit.setAccessible(true);
    edit.invoke(activity, 0);
    render(activity, "editor", 360, 800);
    View editor = (View) get(activity, "root");
    assertNotNull(findText(editor, "IP addresses or IP:port · up to 100"));
    assertNotNull(findText(editor, android.text.TextUtils.join("\n", MainActivity.resolverAddresses(profile()))));
    assertNull(findText(editor, "Group settings"));
    assertNull(findText(editor, "Organize resolvers"));
    TunnelService.state = "Connected";
    TunnelService.instance = new TunnelService();
    JSONArray live = new JSONArray();
    for (int i = 0; i < 8; i++)
      live.put(
          new JSONObject()
              .put("endpoint", "192.0.2." + (i + 1) + ":53")
              .put("state", i == 6 ? "yellow" : i == 7 ? "red" : "green")
              .put("status", i == 6 ? "Degraded" : i == 7 ? "Unavailable" : "Active")
              .put("streams", i == 7 ? 0 : 3)
              .put("transport", i == 0 ? "tcp" : "udp")
              .put("rtt_ms", 43 + i * 4));
    TunnelService.stats =
        new JSONObject()
            .put("transport_version", BuildConfig.VERSION_NAME)
            .put("sample_ms", 1000)
            .put("uploaded", 2120000)
            .put("downloaded", 6520000)
            .put("streams", 8)
            .put("group_count", 4)
            .put("resolvers", live)
            .toString();
    ShadowSystemClock.advanceBy(Duration.ofSeconds(2));
    page(activity, "servers");
    TunnelService.stats =
        new JSONObject(TunnelService.stats)
            .put("sample_ms", 2000)
            .put("uploaded", 2200000)
            .put("downloaded", 6960000)
            .put("proxy_upload_pending_bytes", 15360)
            .toString();
    pageSummary(activity);
    assertEquals("0.64", ((TextView) get(activity, "upValue")).getText().toString());
    assertEquals("3.52", ((TextView) get(activity, "downValue")).getText().toString());
    render(activity, "connected", 360, 800);
    page(activity, "diagnostics");
    render(activity, "resolvers-live", 360, 800);
    java.util.Map<?, ?> rows = (java.util.Map<?, ?>) get(activity, "resolverCards");
    assertEquals(8, rows.size());
    for (Object card : rows.values())
      assertTrue(((TextView) get(card, "detail")).getText().toString().contains("streams"));
    assertTrue(
        ((TextView) get(rows.get("192.0.2.1:53"), "detail")).getText().toString().contains("TCP"));
    assertTrue(
        ((TextView) get(rows.get("192.0.2.2:53"), "detail")).getText().toString().contains("UDP"));
    assertNull(
        "manual parameter discovery must be absent",
        findText((View) get(activity, "root"), "Find optimal parameters"));
    android.widget.Switch capture = findSwitch((View) get(activity, "root"));
    assertNotNull(capture);
    capture.setChecked(false);
    android.widget.Button copy = (android.widget.Button) get(activity, "debugCopy");
    assertFalse(copy.isEnabled());
    capture.setChecked(true);
    TunnelService.debugStats = "{\"queries\":17}";
    page(activity, "updateResolverCards");
    assertTrue(copy.isEnabled());
    copy.performClick();
    assertEquals(
        TunnelService.debugStats,
        activity
            .getSystemService(android.content.ClipboardManager.class)
            .getPrimaryClip()
            .getItemAt(0)
            .getText()
            .toString());
    capture.setChecked(false);
    assertEquals("{}", TunnelService.debugStats);
    assertFalse(copy.isEnabled());
    TunnelService.instance = null;
    TunnelService.state = "Disconnected";
    TunnelService.stats = "{}";
    page(activity, "updateResolverCards");
    assertNotNull(get(activity, "latencyButton"));
    controller.pause().stop().destroy();
  }

  static TextView findText(View root, String text) {
    if (root instanceof TextView && ((TextView) root).getText().toString().equals(text))
      return (TextView) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        TextView match = findText(((ViewGroup) root).getChildAt(i), text);
        if (match != null) return match;
      }
    return null;
  }

  static android.widget.Switch findSwitch(View root) {
    if (root instanceof android.widget.Switch) return (android.widget.Switch) root;
    if (root instanceof ViewGroup)
      for (int i = 0; i < ((ViewGroup) root).getChildCount(); i++) {
        android.widget.Switch match = findSwitch(((ViewGroup) root).getChildAt(i));
        if (match != null) return match;
      }
    return null;
  }

  static void pageSummary(MainActivity activity) throws Exception {
    Method m = MainActivity.class.getDeclaredMethod("connectionSummary");
    m.setAccessible(true);
    m.invoke(activity);
  }

  @Test
  public void narrowScreenLargeFont() throws Exception {
    RuntimeEnvironment.setQualifiers("w320dp-h720dp-mdpi");
    RuntimeEnvironment.setFontScale(1.3f);
    var controller = Robolectric.buildActivity(MainActivity.class).setup();
    MainActivity activity = controller.get();
    set(activity, "profiles", new JSONArray().put(profile()));
    set(activity, "selected", 0);
    page(activity, "servers");
    render(activity, "narrow-font-130", 320, 720);
    page(activity, "diagnostics");
    render(activity, "diagnostics-narrow-font-130", 320, 720);
    controller.pause().stop().destroy();
    RuntimeEnvironment.setFontScale(1f);
  }
}
