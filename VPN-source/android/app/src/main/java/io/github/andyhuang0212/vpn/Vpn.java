package io.github.andyhuang0212.vpn;

import android.content.ComponentName;
import android.content.Context;
import android.content.SharedPreferences;
import android.net.VpnService;
import android.service.quicksettings.TileService;

import com.wireguard.android.backend.BackendException;
import com.wireguard.android.backend.GoBackend;
import com.wireguard.android.backend.Statistics;
import com.wireguard.android.backend.Tunnel;
import com.wireguard.config.Config;
import com.wireguard.config.InetNetwork;
import com.wireguard.config.Interface;
import com.wireguard.config.Peer;
import com.wireguard.crypto.Key;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayInputStream;
import java.net.Inet4Address;
import java.net.InetAddress;
import java.nio.charset.StandardCharsets;
import java.util.Base64;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

/** VPN 的狀態與動作；畫面、快速設定磁磚、開機啟動共用同一份。 */
final class Vpn implements Tunnel {
    /** 還沒取得系統的 VPN 授權，要開畫面請使用者同意 */
    static final class NeedPermission extends Exception {
        NeedPermission() {
            super("需要允許建立 VPN 連線");
        }
    }

    static final ExecutorService WORK = Executors.newCachedThreadPool();

    private final Context context;
    private final GoBackend backend;
    private final SharedPreferences prefs;
    private volatile boolean up;
    private volatile boolean everOn;
    private volatile long startedAt;
    private volatile long since;

    Vpn(Context c) {
        context = c;
        backend = new GoBackend(c);
        prefs = c.getSharedPreferences("vpn", Context.MODE_PRIVATE);
    }

    @Override
    public String getName() {
        return "vpn";
    }

    @Override
    public void onStateChange(State s) {
        up = s == State.UP;
        if (!up) since = 0;
        prefs.edit().putBoolean("up", up).apply();   // 更新 App 會直接結束程式，之後靠它恢復連線
        TileService.requestListeningState(context, new ComponentName(context, ToggleTile.class));
    }

    boolean isUp() {
        return up;
    }

    Config config() throws Exception {
        String text = prefs.getString("conf", null);
        if (text == null) throw new Exception("還沒匯入設定");
        return parse(text);
    }

    static Config parse(String text) throws Exception {
        try {
            Config c = Config.parse(new ByteArrayInputStream(text.replace("\ufeff", "").getBytes(StandardCharsets.UTF_8)));
            if (c.getPeers().size() != 1 || c.getPeers().get(0).getEndpoint().isEmpty() || address(c, true) == null)
                throw new Exception("設定不完整，請重新複製整份設定檔");
            return c;
        } catch (com.wireguard.config.BadConfigException | IllegalArgumentException e) {
            throw new Exception("這不是 WireGuard 設定檔，或內容不完整");
        }
    }

    static String address(Config c, boolean v4) {
        for (InetNetwork n : c.getInterface().getAddresses())
            if (n.getAddress() instanceof Inet4Address == v4) return n.getAddress().getHostAddress();
        return null;
    }

    static String name(String conf) {
        Matcher m = Pattern.compile("^# VPN = (\\S.{0,39})$", Pattern.MULTILINE).matcher(conf.replace("\r", ""));
        return m.find() ? m.group(1).trim() : "VPN";
    }

    boolean wasUp() {
        return prefs.getBoolean("up", false);
    }

    JSONObject settings() throws JSONException {
        return new JSONObject(prefs.getString("settings",
                "{\"lan\":false,\"bypass\":[],\"apps\":[],\"autoConnect\":false,\"killSwitch\":false,\"routes\":[]}"));
    }

    /** 匯入的設定加上分流和阻擋內容：routes、dns 由介面算好（index.html 的 buildRoutes、filterDns） */
    static Config build(Config c, JSONObject settings, java.util.function.Predicate<String> installed) throws Exception {
        Interface in = c.getInterface();
        Interface.Builder ib = new Interface.Builder().setKeyPair(in.getKeyPair()).addAddresses(in.getAddresses())
                .setMtu(in.getMtu().orElse(1380));
        JSONArray dns = settings.optJSONArray("dns");   // 舊版存的設定沒有這一項
        if (dns == null || dns.length() == 0) ib.addDnsServers(in.getDnsServers());
        else for (int i = 0; i < dns.length(); i++) ib.addDnsServer(InetNetwork.parse(dns.getString(i)).getAddress());
        JSONArray apps = settings.getJSONArray("apps");
        for (int i = 0; i < apps.length(); i++)
            if (installed.test(apps.getString(i))) ib.excludeApplication(apps.getString(i));   // 已移除的 App 會讓連線失敗
        Peer p = c.getPeers().get(0);
        Peer.Builder pb = new Peer.Builder().setPublicKey(p.getPublicKey()).setEndpoint(p.getEndpoint().get()).setPersistentKeepalive(25);
        if (p.getPreSharedKey().isPresent()) pb.setPreSharedKey(p.getPreSharedKey().get());
        JSONArray routes = settings.getJSONArray("routes");
        if (routes.length() == 0) throw new Exception("請先開啟 VPN App 完成設定");
        for (int i = 0; i < routes.length(); i++) pb.addAllowedIp(InetNetwork.parse(routes.getString(i)));
        return new Config.Builder().setInterface(ib.build()).addPeer(pb.build()).build();
    }

    synchronized void connect() throws Exception {
        Config c = build(config(), settings(), id -> {
            try {
                context.getPackageManager().getPackageInfo(id, 0);
                return true;
            } catch (android.content.pm.PackageManager.NameNotFoundException e) {
                return false;
            }
        });
        if (VpnService.prepare(context) != null) throw new NeedPermission();
        startedAt = System.currentTimeMillis();
        since = 0;
        everOn = false;
        try {
            backend.setState(this, State.UP, c);
        } catch (BackendException e) {
            if (e.getReason() == BackendException.Reason.VPN_NOT_AUTHORIZED) throw new NeedPermission();
            if (e.getReason() == BackendException.Reason.DNS_RESOLUTION_FAILURE) throw new Exception("查不到伺服器的 IP，請檢查網路");
            throw new Exception("無法建立連線（" + e.getReason() + "）");
        }
    }

    synchronized void disconnect() throws Exception {
        backend.setState(this, State.DOWN, null);
    }

    void toggle() throws Exception {
        if (up) disconnect();
        else connect();
    }

    JSONObject importConf(String text) throws Exception {
        Config c = parse(text);
        if (up) disconnect();
        prefs.edit().putString("conf", text).apply();
        return profile(c, text);
    }

    void remove() throws Exception {
        if (up) disconnect();
        prefs.edit().remove("conf").apply();
    }

    void saveSettings(JSONObject s) throws Exception {
        JSONArray r = s.getJSONArray("routes");
        for (int i = 0; i < r.length(); i++) InetNetwork.parse(r.getString(i));
        JSONArray dns = s.optJSONArray("dns");
        for (int i = 0; dns != null && i < dns.length(); i++) InetNetwork.parse(dns.getString(i));
        s.remove("excluded");
        prefs.edit().putString("settings", s.toString()).apply();
        if (up) connect();
    }

    private static JSONObject profile(Config c, String text) throws JSONException {
        JSONArray dns = new JSONArray();
        for (InetAddress a : c.getInterface().getDnsServers()) dns.put(a.getHostAddress());
        return new JSONObject().put("name", name(text)).put("endpoint", c.getPeers().get(0).getEndpoint().get().toString())
                .put("address4", address(c, true)).put("address6", address(c, false)).put("dns", dns);
    }

    JSONObject state() throws Exception {
        JSONObject set = settings();
        set.remove("routes");
        JSONObject o = new JSONObject().put("platform", "android").put("service", "ok").put("version", BuildConfig.VERSION_NAME)
                .put("settings", set).put("status", "off").put("error", "").put("since", 0).put("rx", 0).put("tx", 0).put("profile", JSONObject.NULL);
        String text = prefs.getString("conf", null);
        if (text == null) return o;
        Config c = parse(text);
        o.put("profile", profile(c, text));
        if (!up) return o;
        Statistics st = backend.getStatistics(this);
        long now = System.currentTimeMillis(), hs = 0;
        for (Key k : st.peers()) {
            Statistics.PeerStats p = st.peer(k);
            if (p != null) hs = Math.max(hs, p.latestHandshakeEpochMillis());
        }
        o.put("rx", st.totalRx()).put("tx", st.totalTx());
        if (hs > 0 && now - hs < 180_000) {
            if (since == 0) since = now;
            everOn = true;
            o.put("status", "on").put("since", since);
        } else {
            o.put("status", everOn ? "retrying" : "connecting");
            if (!everOn && now - startedAt > 12_000)
                o.put("error", "伺服器沒有回應。請確認 VM 已開機、Oracle 安全清單有開 UDP " + c.getPeers().get(0).getEndpoint().get().getPort() + "，而且這台裝置沒有被停用");
        }
        return o;
    }

    /** 和伺服器 state.go 的 apiToken 算法相同 */
    static String token(byte[] psk) throws Exception {
        Mac m = Mac.getInstance("HmacSHA256");
        m.init(new SecretKeySpec(psk, "HmacSHA256"));
        return Base64.getUrlEncoder().withoutPadding().encodeToString(m.doFinal("vpn-api-v1".getBytes(StandardCharsets.UTF_8)));
    }

    static String apiHost(Config c) {
        String a = address(c, true);
        return a.substring(0, a.lastIndexOf('.')) + ".1:8778";
    }
}
