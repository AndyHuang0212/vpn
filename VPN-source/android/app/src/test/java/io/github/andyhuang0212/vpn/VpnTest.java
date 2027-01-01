package io.github.andyhuang0212.vpn;

import static org.junit.Assert.assertEquals;
import static org.junit.Assert.assertFalse;
import static org.junit.Assert.assertThrows;
import static org.junit.Assert.assertTrue;

import com.wireguard.config.Config;

import org.junit.Test;

public class VpnTest {
    private static final String KEY = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=";
    private static final String CONF = "# VPN = Tokyo\r\n[Interface]\r\nPrivateKey = " + KEY + "\r\nAddress = 10.77.0.5/32, fd12::5/128\r\nDNS = 1.1.1.1\r\nMTU = 1380\r\n\r\n"
            + "[Peer]\r\nPublicKey = " + KEY + "\r\nPresharedKey = " + KEY + "\r\nAllowedIPs = 0.0.0.0/0, ::/0\r\nEndpoint = 203.0.113.10:51820\r\nPersistentKeepalive = 25\r\n";

    @Test
    public void parsesServerConf() throws Exception {
        Config c = Vpn.parse(CONF);
        assertEquals("10.77.0.5", Vpn.address(c, true));
        assertEquals("10.77.0.1:8778", Vpn.apiHost(c));
        assertEquals("Tokyo", Vpn.name(CONF));
        assertEquals("VPN", Vpn.name("[Interface]"));
    }

    @Test
    public void scannerDependencyIsPackaged() throws Exception {   // 少了它，按「掃描 QR code」會閃退
        Class.forName("androidx.core.content.ContextCompat", false, getClass().getClassLoader());
    }

    @Test
    public void rejectsBadConf() {
        for (String s : new String[]{"", "hello", "[Interface]\nPrivateKey = x", CONF.replace("Endpoint", "# Endpoint")})
            assertThrows(Exception.class, () -> Vpn.parse(s));
    }

    @Test
    public void comparesVersions() {
        assertTrue(Updater.newer("v1.3.0", "1.2.9"));
        assertTrue(Updater.newer("v1.10.0", "1.9.0"));
        for (String s : new String[]{"v1.3.0", "v1.2.9", "beta", "v1.4.0-rc1"}) assertFalse(s, Updater.newer(s, "1.3.0"));
    }

    @Test
    public void tokenMatchesServer() throws Exception {   // 和 pc、server 的結果要一樣
        assertEquals("cwUMlyb1tXtwPb3YkEiR8_zAZuGBUSyAymE8b6IkQDw", Vpn.token(new byte[32]));
    }
}
