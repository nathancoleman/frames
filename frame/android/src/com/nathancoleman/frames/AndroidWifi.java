package com.nathancoleman.frames;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.net.ConnectivityManager;
import android.net.NetworkInfo;
import android.net.wifi.ScanResult;
import android.net.wifi.SupplicantState;
import android.net.wifi.WifiConfiguration;
import android.net.wifi.WifiInfo;
import android.net.wifi.WifiManager;
import android.os.Handler;
import android.util.Log;

import com.nathancoleman.frames.core.Provisioning;

import java.lang.reflect.Method;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Wi-Fi client and setup hotspot on Android 6 (API 23). The hotspot uses the hidden
 * WifiManager.setWifiApEnabled, which needs WRITE_SETTINGS (granted by install.sh).
 *
 * Untested on hardware yet: whether each frame's Wi-Fi driver supports AP mode is the first
 * thing to check when the frames arrive (docs/bring-up.md).
 */
final class AndroidWifi implements Provisioning.WifiController {
    private static final String TAG = "Frames.Wifi";
    private static final long CONNECT_TIMEOUT_MS = 40000;
    /** WifiConfiguration.KeyMgmt.WPA2_PSK is hidden on API 23; its value is 4. */
    private static final int KEY_MGMT_WPA2_PSK = 4;

    private final Context context;
    private final WifiManager wifi;
    private final ConnectivityManager connectivity;
    private final Handler handler;
    private final Runnable onConnectivityChanged;
    private volatile List<Provisioning.Network> lastScan = new ArrayList<>();
    private volatile boolean hasSaved;

    AndroidWifi(Context context, Handler handler, Runnable onConnectivityChanged) {
        this.context = context.getApplicationContext();
        this.wifi = (WifiManager) this.context.getSystemService(Context.WIFI_SERVICE);
        this.connectivity = (ConnectivityManager) this.context.getSystemService(Context.CONNECTIVITY_SERVICE);
        this.handler = handler;
        this.onConnectivityChanged = onConnectivityChanged;
        refreshSaved();

        IntentFilter f = new IntentFilter();
        f.addAction(WifiManager.SCAN_RESULTS_AVAILABLE_ACTION);
        f.addAction(WifiManager.NETWORK_STATE_CHANGED_ACTION);
        f.addAction(ConnectivityManager.CONNECTIVITY_ACTION);
        this.context.registerReceiver(new BroadcastReceiver() {
            @Override
            public void onReceive(Context c, Intent intent) {
                if (WifiManager.SCAN_RESULTS_AVAILABLE_ACTION.equals(intent.getAction())) {
                    readScan();
                } else {
                    refreshSaved();
                    AndroidWifi.this.onConnectivityChanged.run();
                }
            }
        }, f, null, handler);
    }

    @Override
    public String connectedSsid() {
        NetworkInfo ni = connectivity.getNetworkInfo(ConnectivityManager.TYPE_WIFI);
        if (ni == null || !ni.isConnected()) return null;
        WifiInfo info = wifi.getConnectionInfo();
        if (info == null || info.getSupplicantState() != SupplicantState.COMPLETED) return null;
        String ssid = unquote(info.getSSID());
        return ssid == null || ssid.isEmpty() || "<unknown ssid>".equals(ssid) ? null : ssid;
    }

    @Override
    public boolean hasSavedNetwork() {
        return hasSaved;
    }

    /** getConfiguredNetworks returns null while Wi-Fi is off (hotspot on), so cache it. */
    private void refreshSaved() {
        List<WifiConfiguration> configs = wifi.getConfiguredNetworks();
        if (configs != null) hasSaved = !configs.isEmpty();
    }

    @Override
    public List<Provisioning.Network> lastScan() {
        return lastScan;
    }

    @Override
    public void scan() {
        if (isHotspotOn()) return;
        if (!wifi.isWifiEnabled()) wifi.setWifiEnabled(true);
        wifi.startScan();
        readScan();
    }

    private void readScan() {
        List<ScanResult> results = wifi.getScanResults();
        if (results == null) return;
        Map<String, Provisioning.Network> best = new LinkedHashMap<>();
        for (ScanResult r : results) {
            if (r.SSID == null || r.SSID.isEmpty()) continue;
            if (r.frequency > 4900) continue; // these chips are 2.4 GHz only
            int bars = WifiManager.calculateSignalLevel(r.level, 5);
            boolean secure = r.capabilities != null && (r.capabilities.contains("WPA") || r.capabilities.contains("WEP"));
            Provisioning.Network existing = best.get(r.SSID);
            if (existing == null || existing.signal < bars) best.put(r.SSID, new Provisioning.Network(r.SSID, bars, secure));
        }
        List<Provisioning.Network> list = new ArrayList<>(best.values());
        Collections.sort(list, new Comparator<Provisioning.Network>() {
            public int compare(Provisioning.Network a, Provisioning.Network b) {
                return b.signal - a.signal;
            }
        });
        if (!list.isEmpty()) lastScan = list;
    }

    @Override
    public void startHotspot(String ssid, String passphrase) throws Exception {
        WifiConfiguration ap = new WifiConfiguration();
        ap.SSID = ssid;
        ap.preSharedKey = passphrase;
        ap.allowedKeyManagement.set(KEY_MGMT_WPA2_PSK);
        wifi.setWifiEnabled(false);
        Method m = WifiManager.class.getMethod("setWifiApEnabled", WifiConfiguration.class, boolean.class);
        Object ok = m.invoke(wifi, ap, true);
        if (!Boolean.TRUE.equals(ok)) throw new IllegalStateException("setWifiApEnabled returned " + ok);
        Log.i(TAG, "hotspot " + ssid + " starting");
    }

    @Override
    public void stopHotspot() {
        try {
            Method m = WifiManager.class.getMethod("setWifiApEnabled", WifiConfiguration.class, boolean.class);
            m.invoke(wifi, null, false);
        } catch (Exception e) {
            Log.w(TAG, "stopping hotspot", e);
        }
        wifi.setWifiEnabled(true);
    }

    boolean isHotspotOn() {
        try {
            Method m = WifiManager.class.getMethod("isWifiApEnabled");
            return Boolean.TRUE.equals(m.invoke(wifi));
        } catch (Exception e) {
            return false;
        }
    }

    @Override
    public void connect(final String ssid, final String password, final Provisioning.ConnectCallback callback) {
        final AtomicBoolean done = new AtomicBoolean(false);
        final int[] netId = {-1};
        final BroadcastReceiver[] receiver = new BroadcastReceiver[1];
        final Runnable[] timeout = new Runnable[1];

        final Runnable finishOk = new Runnable() {
            public void run() {
                if (!done.compareAndSet(false, true)) return;
                cleanup(receiver[0], timeout[0]);
                wifi.saveConfiguration();
                refreshSaved();
                callback.onResult(true, null);
            }
        };
        final Runnable[] finishFail = new Runnable[1];
        final String[] reason = {null};
        finishFail[0] = new Runnable() {
            public void run() {
                if (!done.compareAndSet(false, true)) return;
                cleanup(receiver[0], timeout[0]);
                if (netId[0] >= 0) wifi.removeNetwork(netId[0]);
                wifi.saveConfiguration();
                refreshSaved();
                callback.onResult(false, reason[0] != null ? reason[0] : "Couldn't join " + ssid);
            }
        };
        timeout[0] = new Runnable() {
            public void run() {
                reason[0] = "Timed out joining " + ssid + ". Check it's a 2.4 GHz network and in range.";
                finishFail[0].run();
            }
        };

        receiver[0] = new BroadcastReceiver() {
            @Override
            public void onReceive(Context c, Intent intent) {
                if (WifiManager.SUPPLICANT_STATE_CHANGED_ACTION.equals(intent.getAction())) {
                    int err = intent.getIntExtra(WifiManager.EXTRA_SUPPLICANT_ERROR, -1);
                    if (err == WifiManager.ERROR_AUTHENTICATING) {
                        reason[0] = "Wrong password for " + ssid;
                        finishFail[0].run();
                    }
                } else if (ssid.equals(connectedSsid())) {
                    finishOk.run();
                }
            }
        };
        IntentFilter f = new IntentFilter();
        f.addAction(WifiManager.SUPPLICANT_STATE_CHANGED_ACTION);
        f.addAction(WifiManager.NETWORK_STATE_CHANGED_ACTION);
        context.registerReceiver(receiver[0], f, null, handler);
        handler.postDelayed(timeout[0], CONNECT_TIMEOUT_MS);

        handler.post(new Runnable() {
            public void run() {
                if (!wifi.isWifiEnabled()) wifi.setWifiEnabled(true);
                waitForWifiThen(10, new Runnable() {
                    public void run() {
                        List<WifiConfiguration> existing = wifi.getConfiguredNetworks();
                        if (existing != null) {
                            for (WifiConfiguration c : existing) {
                                if (ssid.equals(unquote(c.SSID))) wifi.removeNetwork(c.networkId);
                            }
                        }
                        WifiConfiguration conf = new WifiConfiguration();
                        conf.SSID = quote(ssid);
                        if (password == null || password.isEmpty()) {
                            conf.allowedKeyManagement.set(WifiConfiguration.KeyMgmt.NONE);
                        } else {
                            conf.preSharedKey = quote(password);
                        }
                        netId[0] = wifi.addNetwork(conf);
                        if (netId[0] < 0) {
                            reason[0] = "Android refused the network settings for " + ssid;
                            finishFail[0].run();
                            return;
                        }
                        wifi.enableNetwork(netId[0], true);
                        wifi.reconnect();
                    }
                });
            }
        });
    }

    private void waitForWifiThen(final int triesLeft, final Runnable then) {
        if (wifi.getWifiState() == WifiManager.WIFI_STATE_ENABLED || triesLeft <= 0) {
            then.run();
            return;
        }
        handler.postDelayed(new Runnable() {
            public void run() {
                waitForWifiThen(triesLeft - 1, then);
            }
        }, 500);
    }

    private void cleanup(BroadcastReceiver r, Runnable timeout) {
        try {
            context.unregisterReceiver(r);
        } catch (IllegalArgumentException ignored) {
        }
        handler.removeCallbacks(timeout);
    }

    private static String quote(String s) {
        return "\"" + s + "\"";
    }

    private static String unquote(String s) {
        if (s != null && s.length() >= 2 && s.startsWith("\"") && s.endsWith("\"")) return s.substring(1, s.length() - 1);
        return s;
    }
}
