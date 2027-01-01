package io.github.andyhuang0212.vpn;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.content.pm.ResolveInfo;
import android.graphics.Insets;
import android.net.Uri;
import android.net.VpnService;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.view.WindowInsets;
import android.webkit.JavascriptInterface;
import android.webkit.WebResourceRequest;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import com.google.zxing.integration.android.IntentIntegrator;
import com.google.zxing.integration.android.IntentResult;
import com.wireguard.config.Config;
import com.wireguard.crypto.Key;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.HashSet;
import java.util.Set;

/** 顯示共用介面（assets/index.html），並執行介面要求的動作 */
public final class MainActivity extends Activity {
    private static final int REQ_VPN = 1, REQ_OPEN = 2, REQ_SAVE = 3;

    private WebView web;
    private Vpn vpn;
    private int waiting;          // 等待系統畫面（授權、掃描、選檔）結果的呼叫編號
    private String toSave;

    @SuppressLint({"SetJavaScriptEnabled", "AddJavascriptInterface"})   // 只載入 App 內附的頁面，其他網址一律擋掉
    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        vpn = VpnApp.vpn(this);
        web = new WebView(this);
        web.setBackgroundColor(getColor(R.color.bg));
        web.getSettings().setJavaScriptEnabled(true);
        web.getSettings().setAllowContentAccess(false);
        web.setWebViewClient(new WebViewClient() {
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, WebResourceRequest r) {
                return true;
            }
        });
        web.addJavascriptInterface(new Bridge(), "AndroidBridge");
        FrameLayout root = new FrameLayout(this);
        root.setBackgroundColor(getColor(R.color.bg));
        root.addView(web);
        root.setOnApplyWindowInsetsListener((v, in) -> {
            if (Build.VERSION.SDK_INT >= 30) {
                Insets i = in.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                v.setPadding(i.left, i.top, i.right, i.bottom);
                return WindowInsets.CONSUMED;
            }
            v.setPadding(in.getSystemWindowInsetLeft(), in.getSystemWindowInsetTop(), in.getSystemWindowInsetRight(), in.getSystemWindowInsetBottom());
            return in.consumeSystemWindowInsets();
        });
        setContentView(root);
        web.loadUrl("file:///android_asset/index.html");
    }

    @Override
    protected void onPause() {
        super.onPause();
        web.onPause();
    }

    @Override
    protected void onResume() {
        super.onResume();
        web.onResume();
    }

    @Override
    protected void onDestroy() {
        web.destroy();
        super.onDestroy();
    }

    private void reply(int id, boolean ok, Object value) {
        String json = value == null ? "null" : value instanceof String ? JSONObject.quote((String) value) : value.toString();
        // U+2028、U+2029 在 JSON 合法，但放進程式碼會斷行
        String js = "__reply(" + id + "," + ok + "," + json.replace("\u2028", "\\u2028").replace("\u2029", "\\u2029") + ")";
        runOnUiThread(() -> {
            if (!isDestroyed()) web.evaluateJavascript(js, null);
        });
    }

    private final class Bridge {
        @JavascriptInterface
        public void call(int id, String method, String args) {
            Vpn.WORK.execute(() -> {
                try {
                    handle(id, method, args);
                } catch (Vpn.NeedPermission e) {
                    runOnUiThread(() -> askPermission(id));
                } catch (Exception e) {
                    reply(id, false, e.getMessage() == null ? e.toString() : e.getMessage());
                }
            });
        }
    }

    private void handle(int id, String method, String args) throws Exception {
        switch (method) {
            case "state" -> reply(id, true, vpn.state());
            case "connect" -> {
                vpn.connect();
                reply(id, true, true);
            }
            case "disconnect" -> {
                vpn.disconnect();
                reply(id, true, true);
            }
            case "import" -> reply(id, true, vpn.importConf(new JSONObject(args).getString("text")));
            case "remove" -> {
                vpn.remove();
                reply(id, true, true);
            }
            case "saveSettings" -> {
                vpn.saveSettings(new JSONObject(args));
                reply(id, true, true);
            }
            case "api" -> reply(id, true, api(new JSONObject(args)));
            case "publicIp" -> reply(id, true, publicIp());
            case "checkUpdate" -> {
                Updater.Release r = Updater.find();
                reply(id, true, new JSONObject().put("version", r == null ? "" : r.version()));
            }
            case "update" -> {
                Updater.install(this);
                reply(id, true, true);
            }
            case "apps" -> reply(id, true, apps());
            case "scan" -> runOnUiThread(() -> {
                if (!begin(id)) return;
                new IntentIntegrator(this).setDesiredBarcodeFormats(IntentIntegrator.QR_CODE).setPrompt("掃描 VPN 設定的 QR code")
                        .setBeepEnabled(false).setOrientationLocked(false).initiateScan();
            });
            case "pickFile" -> open(id, new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*"), REQ_OPEN);
            case "saveFile" -> {
                JSONObject o = new JSONObject(args);
                toSave = o.getString("text");
                open(id, new Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                        .setType("application/octet-stream").putExtra(Intent.EXTRA_TITLE, o.getString("name")), REQ_SAVE);
            }
            case "openVpnSettings" -> {
                startActivity(new Intent(Settings.ACTION_VPN_SETTINGS));
                reply(id, true, true);
            }
            default -> throw new Exception("不認得的動作");
        }
    }

    /** 同時只等一個系統畫面；前一個沒有結果的先取消 */
    private boolean begin(int id) {
        if (waiting != 0) reply(waiting, false, "已取消");
        waiting = id;
        return true;
    }

    private void open(int id, Intent i, int req) {
        runOnUiThread(() -> {
            begin(id);
            try {
                startActivityForResult(i, req);
            } catch (ActivityNotFoundException e) {
                waiting = 0;
                reply(id, false, "這台裝置沒有檔案管理 App，請改用貼上");
            }
        });
    }

    private void askPermission(int id) {
        Intent i = VpnService.prepare(this);
        if (i == null) {
            Vpn.WORK.execute(() -> finishConnect(id));
            return;
        }
        begin(id);
        startActivityForResult(i, REQ_VPN);
    }

    private void finishConnect(int id) {
        try {
            vpn.connect();
            reply(id, true, true);
        } catch (Exception e) {
            reply(id, false, e.getMessage());
        }
    }

    @Override
    protected void onActivityResult(int req, int result, Intent data) {
        super.onActivityResult(req, result, data);
        int id = waiting;
        waiting = 0;
        if (id == 0) return;
        IntentResult scan = IntentIntegrator.parseActivityResult(req, result, data);
        if (scan != null) {
            reply(id, true, scan.getContents() == null ? "" : scan.getContents());
            return;
        }
        if (req == REQ_VPN) {
            if (result == RESULT_OK) Vpn.WORK.execute(() -> finishConnect(id));
            else reply(id, false, "沒有允許 VPN 連線。若已開啟其他 VPN 的「永久連線」，要先關閉它");
            return;
        }
        Uri uri = result == RESULT_OK && data != null ? data.getData() : null;
        String text = toSave;
        toSave = null;
        if (uri == null) {
            reply(id, true, req == REQ_OPEN ? "" : false);
            return;
        }
        Vpn.WORK.execute(() -> {
            try {
                if (req == REQ_OPEN) {
                    try (InputStream in = getContentResolver().openInputStream(uri)) {
                        reply(id, true, readAll(in, 64 << 10));
                    }
                } else {
                    try (OutputStream out = getContentResolver().openOutputStream(uri, "wt")) {
                        out.write(text.getBytes(StandardCharsets.UTF_8));
                    }
                    reply(id, true, true);
                }
            } catch (Exception e) {
                reply(id, false, "檔案讀寫失敗：" + e.getMessage());
            }
        });
    }

    private static String readAll(InputStream in, int max) throws IOException {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        byte[] b = new byte[8192];
        for (int n; (n = in.read(b)) > 0; ) {
            out.write(b, 0, n);
            if (out.size() > max) throw new IOException("檔案太大");
        }
        return out.toString("UTF-8");
    }

    private JSONObject api(JSONObject in) throws Exception {
        if (!vpn.isUp()) throw new Exception("要先連上 VPN");
        String path = in.getString("path"), method = in.getString("method"), body = in.optString("body");
        if (!path.matches("/api/[a-z0-9/]+")) throw new Exception("路徑不對");
        Config c = vpn.config();
        Key psk = c.getPeers().get(0).getPreSharedKey().orElseThrow(() -> new Exception("這份設定不支援裝置管理"));
        HttpURLConnection h = (HttpURLConnection) new URL("http://" + Vpn.apiHost(c) + path).openConnection();
        try {
            h.setConnectTimeout(10_000);
            h.setReadTimeout(15_000);
            h.setRequestMethod(method);
            h.setRequestProperty("Authorization", "Bearer " + Vpn.token(psk.getBytes()));
            long t = System.nanoTime();
            if (method.equals("POST")) {
                h.setDoOutput(true);
                h.getOutputStream().write(body.getBytes(StandardCharsets.UTF_8));
            }
            int code = h.getResponseCode();
            InputStream s = code < 400 ? h.getInputStream() : h.getErrorStream();
            String out = s == null ? "" : readAll(s, 1 << 20);
            if (s != null) s.close();   // 讀完就關，連線才會重複使用
            return new JSONObject().put("status", code).put("body", out).put("ms", (System.nanoTime() - t) / 1_000_000);
        } catch (IOException e) {
            h.disconnect();
            throw new Exception("連不到伺服器的管理功能");
        }
    }

    private String publicIp() throws Exception {
        HttpURLConnection h = (HttpURLConnection) new URL("https://api.ipify.org").openConnection();
        try {
            h.setConnectTimeout(8000);
            h.setReadTimeout(8000);
            h.setRequestProperty("Connection", "close");   // 開關 VPN 後不能沿用舊連線
            String ip = readAll(h.getInputStream(), 100).trim();
            if (!ip.matches("[0-9a-fA-F.:]+")) throw new IOException();
            return ip;
        } catch (IOException e) {
            throw new Exception("查不到目前的 IP");
        } finally {
            h.disconnect();
        }
    }

    private JSONArray apps() throws Exception {
        PackageManager pm = getPackageManager();
        JSONArray res = new JSONArray();
        Set<String> seen = new HashSet<>();
        seen.add(getPackageName());
        for (ResolveInfo r : pm.queryIntentActivities(new Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER), 0))
            if (seen.add(r.activityInfo.packageName))
                res.put(new JSONObject().put("id", r.activityInfo.packageName).put("name", r.activityInfo.applicationInfo.loadLabel(pm).toString()));
        return res;
    }
}
