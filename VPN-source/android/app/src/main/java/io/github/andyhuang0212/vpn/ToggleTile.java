package io.github.andyhuang0212.vpn;

import android.app.PendingIntent;
import android.content.Intent;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.service.quicksettings.Tile;
import android.service.quicksettings.TileService;

/** 下拉快速設定的磁磚：點一下開關 VPN */
public final class ToggleTile extends TileService {
    private final Handler main = new Handler(Looper.getMainLooper());

    @Override
    public void onStartListening() {
        update();
    }

    @Override
    public void onClick() {
        Vpn vpn = VpnApp.vpn(this);
        Vpn.WORK.execute(() -> {
            try {
                vpn.toggle();
                main.post(this::update);
            } catch (Exception e) {   // 還沒授權或還沒匯入設定：開 App 處理
                main.post(this::openApp);
            }
        });
    }

    @SuppressWarnings("deprecation")
    private void openApp() {
        Intent i = new Intent(this, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        if (Build.VERSION.SDK_INT >= 34) startActivityAndCollapse(PendingIntent.getActivity(this, 0, i, PendingIntent.FLAG_IMMUTABLE));
        else startActivityAndCollapse(i);
    }

    private void update() {
        Tile t = getQsTile();
        if (t == null) return;
        boolean up = VpnApp.vpn(this).isUp();
        t.setState(up ? Tile.STATE_ACTIVE : Tile.STATE_INACTIVE);
        if (Build.VERSION.SDK_INT >= 29) t.setSubtitle(up ? "已開啟" : "已關閉");
        t.updateTile();
    }
}
