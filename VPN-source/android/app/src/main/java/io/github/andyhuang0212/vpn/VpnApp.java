package io.github.andyhuang0212.vpn;

import android.app.Application;
import android.content.Context;
import android.util.Log;

import com.wireguard.android.backend.GoBackend;

public final class VpnApp extends Application {
    private Vpn vpn;

    @Override
    public void onCreate() {
        super.onCreate();
        vpn = new Vpn(this);
        // 系統的「永久連線的 VPN」要求啟動時
        GoBackend.setAlwaysOnCallback(() -> connectInBackground(vpn));
    }

    static Vpn vpn(Context c) {
        return ((VpnApp) c.getApplicationContext()).vpn;
    }

    static void connectInBackground(Vpn v) {
        Vpn.WORK.execute(() -> {
            // 剛開機時網路可能還沒好
            for (int i = 0; i < 10 && !v.isUp(); i++) {
                try {
                    v.connect();
                    return;
                } catch (Vpn.NeedPermission e) {
                    return;
                } catch (Exception e) {
                    Log.w("VPN", "自動連線失敗：" + e.getMessage());
                }
                try {
                    Thread.sleep(3000);
                } catch (InterruptedException e) {
                    return;
                }
            }
        });
    }
}
