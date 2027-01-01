package io.github.andyhuang0212.vpn;

import android.content.Context;
import android.content.Intent;

import androidx.core.content.FileProvider;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.FileOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.URL;
import java.security.MessageDigest;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** 從 GitHub Release 更新 App。下載後核對雜湊；簽章由 Android 在安裝時核對 */
final class Updater {
    private static final String API = "https://api.github.com/repos/AndyHuang0212/vpn/releases/latest";
    private static final String FILES = "https://github.com/AndyHuang0212/vpn/releases/download/";
    private static final Pattern VERSION = Pattern.compile("v?(\\d{1,6})\\.(\\d{1,6})\\.(\\d{1,6})");

    record Release(String version, String url, String sha256) {
    }

    /** 和 PC 的 newer 相同 */
    static boolean newer(String latest, String current) {
        Matcher a = VERSION.matcher(latest), b = VERSION.matcher(current);
        if (!a.matches() || !b.matches()) return false;
        for (int i = 1; i <= 3; i++) {
            int d = Integer.parseInt(a.group(i)) - Integer.parseInt(b.group(i));
            if (d != 0) return d > 0;
        }
        return false;
    }

    /** 已經是最新版時回傳 null */
    static Release find() throws Exception {
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        get(API, out, 1 << 20);
        try {
            JSONObject o = new JSONObject(out.toString("UTF-8"));
            String tag = o.getString("tag_name");
            if (!newer(tag, BuildConfig.VERSION_NAME)) return null;
            JSONArray assets = o.getJSONArray("assets");
            for (int i = 0; i < assets.length(); i++) {
                JSONObject a = assets.getJSONObject(i);
                String url = a.getString("browser_download_url"), digest = a.optString("digest");
                if (a.getString("name").equals("VPN.apk") && url.startsWith(FILES) && digest.matches("sha256:[0-9a-f]{64}"))
                    return new Release(tag.replaceFirst("^v", ""), url, digest.substring(7));
            }
        } catch (JSONException e) {
            throw new Exception("看不懂 GitHub 的回應，請稍後再試");
        }
        throw new Exception("新版的檔案還沒準備好，請稍後再試");
    }

    /** 下載新版並開啟系統的安裝畫面 */
    static void install(Context c) throws Exception {
        Release r = find();
        if (r == null) throw new Exception("已經是最新版本");
        File dir = new File(c.getCacheDir(), "update"), apk = new File(dir, "VPN.apk");
        if (!dir.isDirectory() && !dir.mkdirs()) throw new Exception("儲存空間不足");
        MessageDigest sum = MessageDigest.getInstance("SHA-256");
        try (OutputStream out = new java.security.DigestOutputStream(new FileOutputStream(apk), sum)) {
            get(r.url, out, 100 << 20);
        }
        StringBuilder hex = new StringBuilder();
        for (byte b : sum.digest()) hex.append(String.format(java.util.Locale.ROOT, "%02x", b));
        if (!hex.toString().equals(r.sha256)) {
            apk.delete();
            throw new Exception("下載的檔案不完整或被改過，沒有安裝。請再試一次");
        }
        c.startActivity(new Intent(Intent.ACTION_VIEW)
                .setDataAndType(FileProvider.getUriForFile(c, c.getPackageName() + ".update", apk), "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION));
    }

    private static void get(String url, OutputStream out, int max) throws Exception {
        HttpURLConnection h = (HttpURLConnection) new URL(url).openConnection();
        try {
            h.setConnectTimeout(10_000);
            h.setReadTimeout(20_000);
            h.setRequestProperty("Connection", "close");   // 開關 VPN 後不能沿用舊連線
            int code = h.getResponseCode();
            if (code != 200) throw new Exception("GitHub 回應 " + code + "，請稍後再試");
            try (InputStream in = h.getInputStream()) {
                byte[] b = new byte[65536];
                int total = 0;
                for (int n; (n = in.read(b)) > 0; ) {
                    if ((total += n) > max) throw new Exception("檔案太大");
                    out.write(b, 0, n);
                }
            }
        } catch (IOException e) {
            throw new Exception("連不到 GitHub 或下載中斷，請檢查網路");
        } finally {
            h.disconnect();
        }
    }
}
