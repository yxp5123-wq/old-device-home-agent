import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.Binder;
import android.os.IBinder;
import java.io.IOException;
import java.io.InputStream;
import java.lang.reflect.Method;
import java.security.MessageDigest;

public final class DashboardNavigationService {
    private static final String PACKAGE = "cn.local.sharpdashboard";
    private static final String SIGNING_SHA256 = "0d3d0d83c2f3298b6bee5068e40f01e8d0eb49ea7df82bb19f3eb692bb28c62b";
    private static final String SOCKET = "zsk.sharp.dashboard-navigation.v1";
    private static final int LEASE_MILLIS = 5000;

    private final Method findService;
    private final Method asInterface;
    private final Method disable;
    private final Method packageAsInterface;
    private final Method getPackageInfo;
    private final int lockFlags;

    private DashboardNavigationService() throws Exception {
        findService = Class.forName("android.os.ServiceManager").getMethod("getService", String.class);
        Class<?> api = Class.forName("com.android.internal.statusbar.IStatusBarService");
        asInterface = Class.forName(api.getName() + "$Stub").getMethod("asInterface", IBinder.class);
        disable = api.getMethod("disable", int.class, IBinder.class, String.class);
        Class<?> packages = Class.forName("android.content.pm.IPackageManager");
        packageAsInterface = Class.forName(packages.getName() + "$Stub").getMethod("asInterface", IBinder.class);
        getPackageInfo = packages.getMethod("getPackageInfo", String.class, int.class, int.class);
        Class<?> flags = Class.forName("android.app.StatusBarManager");
        lockFlags = flags.getField("DISABLE_HOME").getInt(null)
                | flags.getField("DISABLE_RECENT").getInt(null)
                | flags.getField("DISABLE_BACK").getInt(null)
                | flags.getField("DISABLE_SEARCH").getInt(null);
    }

    public static void main(String[] args) throws Exception {
        if (android.os.Process.myUid() != 0) throw new SecurityException("root required");
        DashboardNavigationService service = new DashboardNavigationService();
        LocalServerSocket listener = new LocalServerSocket(SOCKET);
        System.out.println("DASHBOARD_NAVIGATION_READY");
        while (true) {
            LocalSocket connection = listener.accept();
            try {
                service.handle(connection);
            } catch (IOException rejected) {
                // Socket and package lookup failures leave navigation available.
            } finally {
                connection.close();
            }
        }
    }

    private void handle(LocalSocket connection) throws Exception {
        int uid = connection.getPeerCredentials().getUid();
        if (uid < 10000 || !isDashboard(uid)) return;

        connection.setSoTimeout(LEASE_MILLIS);
        InputStream input = connection.getInputStream();
        if (readHeartbeat(input) != 1) return;

        IBinder endpoint = (IBinder) findService.invoke(null, "statusbar");
        if (endpoint == null) return;
        Object service = asInterface.invoke(null, endpoint);
        Binder token = new Binder();
        try {
            disable.invoke(service, lockFlags, token, PACKAGE);
            System.out.println("DASHBOARD_NAVIGATION_LOCKED");
            while (readHeartbeat(input) == 1) {
                // A live lease is renewed by each heartbeat.
            }
        } finally {
            // If clearing the token fails, process exit also releases it.
            disable.invoke(service, 0, token, PACKAGE);
            System.out.println("DASHBOARD_NAVIGATION_RELEASED");
        }
    }

    private static int readHeartbeat(InputStream input) {
        try {
            return input.read();
        } catch (IOException disconnected) {
            return -1;
        }
    }

    private boolean isDashboard(int uid) throws Exception {
        IBinder endpoint = (IBinder) findService.invoke(null, "package");
        if (endpoint == null) return false;
        Object packages = packageAsInterface.invoke(null, endpoint);
        PackageInfo app = (PackageInfo) getPackageInfo.invoke(packages, PACKAGE, PackageManager.GET_SIGNATURES, 0);
        if (app == null || app.applicationInfo.uid != uid || app.signatures == null
                || app.signatures.length != 1) return false;

        byte[] digest = MessageDigest.getInstance("SHA-256").digest(app.signatures[0].toByteArray());
        StringBuilder hex = new StringBuilder(digest.length * 2);
        for (byte value : digest) {
            hex.append(Character.forDigit((value >>> 4) & 15, 16));
            hex.append(Character.forDigit(value & 15, 16));
        }
        return SIGNING_SHA256.contentEquals(hex);
    }
}
