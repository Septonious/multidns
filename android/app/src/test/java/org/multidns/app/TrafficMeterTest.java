package org.multidns.app;

import static org.junit.Assert.*;

import org.json.JSONArray;
import org.json.JSONObject;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.annotation.Config;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = 35)
public class TrafficMeterTest {
  @Test
  public void duplicateSnapshotsAndLateRedrawsCannotInventTraffic() throws Exception {
    TrafficMeter meter = new TrafficMeter();
    JSONObject sample =
        new JSONObject().put("sample_ms", 1000).put("uploaded", 0).put("downloaded", 0);
    meter.update(sample, 5000);
    sample
        .put("sample_ms", 3000)
        .put("uploaded", 2000000)
        .put("downloaded", 1000000)
        .put("proxy_upload_pending_bytes", 8050);
    meter.update(sample, 5300);
    assertEquals(8, meter.uploadMbps, 0.001);
    assertEquals(4, meter.downloadMbps, 0.001);
    assertTrue(meter.description().contains("2.0 MB acknowledged"));
    assertTrue(meter.description().contains("9 kB"));
    meter.update(sample, 6000);
    assertEquals(8, meter.uploadMbps, 0.001);
    meter.update(sample, 8100);
    assertEquals(0, meter.uploadMbps, 0);
    meter.update(sample.put("sample_ms", 6000).put("proxy_upload_pending_bytes", 0), 8200);
    assertEquals(0, meter.uploadMbps, 0);
    assertFalse(meter.description().contains("pending"));
    meter.update(sample.put("sample_ms", 50).put("uploaded", 5000000), 9000);
    assertEquals(0, meter.uploadMbps, 0);
    meter.reset();
    assertFalse(meter.description().contains("5.0 MB"));
  }

  @Test
  public void migrationKeepsRev4IdentityAndRouting() throws Exception {
    JSONObject profile =
        new JSONObject()
            .put("protocol_version", 4)
            .put("client_id", "12345678")
            .put("default_action", "block")
            .put("group_size", 1)
            .put("group_count", 1)
            .put("automatic_groups", false)
            .put("groups", new JSONArray().put(new JSONObject().put("resolvers",
                new JSONArray().put("192.0.2.1").put("[2001:db8::1]:1053"))))
            .put("resolver_pool", new JSONArray().put("192.0.2.1").put("192.0.2.2"))
            .put("timeout_ms", 1500)
            .put("latency_target_ms", 30)
            .put("loaded_rtt_limit_ms", 500)
            .put("window", 8)
            .put("mode", "affinity")
            .put("resolver_settings", new JSONObject())
            .put("obfuscation", "none");
    MainActivity.cleanTransport(profile);
    MainActivity.cleanTransport(profile);
    assertEquals(5, profile.length());
    assertTrue(profile.getBoolean("adaptive"));
    assertEquals("block", profile.getString("default_action"));
    assertEquals("12345678", profile.getString("client_id"));
    for (String field : new String[] {"groups", "group_count", "group_size", "automatic_groups"})
      assertFalse(profile.has(field));
    assertEquals("192.0.2.1,[2001:db8::1]:1053,192.0.2.2",
        android.text.TextUtils.join(",", MainActivity.resolverAddresses(profile)));
    assertEquals(4, profile.getInt("protocol_version"));
  }
}
