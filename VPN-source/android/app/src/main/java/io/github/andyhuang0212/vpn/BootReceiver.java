package io.github.andyhuang0212.vpn;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

import org.json.JSONException;

/** 開機後（或 App 更新後）自動連線 */
public final class BootReceiver extends BroadcastReceiver {
    @Override
    public void onReceive(Context context, Intent intent) {
        String a = intent.getAction();
        if (!Intent.ACTION_BOOT_COMPLETED.equals(a) && !Intent.ACTION_MY_PACKAGE_REPLACED.equals(a)) return;
        Vpn vpn = VpnApp.vpn(context);
        try {
            boolean resume = Intent.ACTION_MY_PACKAGE_REPLACED.equals(a) && vpn.wasUp();
            if (resume || vpn.settings().optBoolean("autoConnect")) VpnApp.connectInBackground(vpn);
        } catch (JSONException ignored) {
        }
    }
}
