import java.lang.reflect.Field;
import java.lang.reflect.InvocationTargetException;
import java.lang.reflect.Method;
import java.lang.reflect.Modifier;

public final class SharpTv {
    private static final String SOURCE_IDS =
        "com.hisilicon.android.tvapi.constant.EnumSourceIndex";

    private final Object sourceManager;
    private final Method currentSource;
    private final Class<?> managerAPI;
    private final Class<?> sourceIds;

    private SharpTv() throws Exception {
        Class<?> managerType = Class.forName("com.hisilicon.android.tvapi.HitvManager");
        Object tv = managerType.getMethod("getInstance").invoke(null);
        sourceManager = managerType.getMethod("getSourceManager").invoke(tv);
        managerAPI = Class.forName("com.hisilicon.android.tvapi.SourceManager");
        currentSource = managerAPI.getMethod("getCurSourceId", int.class);
        sourceIds = Class.forName(SOURCE_IDS);
    }

    private int sourceId() throws Exception {
        return ((Integer) currentSource.invoke(sourceManager, 0)).intValue();
    }

    private String sourceName(int id) throws Exception {
        for (Field candidate : sourceIds.getFields()) {
            String name = candidate.getName();
            if (name.startsWith("SOURCE_") && candidate.getType() == int.class
                && Modifier.isStatic(candidate.getModifiers()) && candidate.getInt(null) == id) {
                return name.substring("SOURCE_".length());
            }
        }
        return "UNKNOWN";
    }

    private int activateSource(int id) throws Exception {
        return ((Integer) managerAPI.getMethod("selectSource", int.class, int.class)
            .invoke(sourceManager, id, 0)).intValue();
    }

    private void deactivateSource(int id) throws Exception {
        managerAPI.getMethod("deselectSource", int.class, boolean.class)
            .invoke(sourceManager, id, true);
    }

    private void select(String input) throws Exception {
        int target = sourceIds.getField("SOURCE_" + input).getInt(null);
        int previous = sourceId();
        if (previous == target) {
            System.out.println("SHARP_TV_RESULT=already_selected");
            printSource(previous);
            return;
        }
        Object ports = managerAPI.getMethod("getSourceList").invoke(sourceManager);
        if (!(ports instanceof java.util.Collection) || !((java.util.Collection<?>) ports).contains(target)) {
            System.out.println("SHARP_TV_RESULT=unsupported");
            printSource(previous);
            return;
        }
        boolean confirmed = false;
        try {
            deactivateSource(previous);
            int driverStatus = activateSource(target);
            System.out.println("SHARP_TV_DRIVER_CODE=" + driverStatus);
            int current = sourceId();
            for (int attempt = 0; current != target && attempt < 17; attempt++) {
                Thread.sleep(175);
                current = sourceId();
            }
            confirmed = current == target;
        } finally {
            if (!confirmed) {
                activateSource(previous);
            }
        }
        System.out.println("SHARP_TV_RESULT=" + (confirmed ? "confirmed" : "unconfirmed"));
        printSource(sourceId());
    }

    private void printSource(int id) throws Exception {
        System.out.println("SHARP_TV_SOURCE_ID=" + id);
        System.out.println("SHARP_TV_SOURCE=" + sourceName(id));
    }

    public static void main(String[] args) {
        int status = 0;
        try {
            if (args.length == 1 && args[0].equals("read")) {
                SharpTv session = new SharpTv();
                session.printSource(session.sourceId());
                System.out.println("SHARP_TV_PORTS=" +
                    session.managerAPI.getMethod("getSourceList").invoke(session.sourceManager));
            } else if (args.length == 2 && args[0].equals("select") && args[1].matches("HDMI[12]")) {
                new SharpTv().select(args[1]);
            } else {
                throw new IllegalArgumentException("use read or select HDMI1 or HDMI2");
            }
        } catch (Throwable error) {
            Throwable cause = error instanceof InvocationTargetException
                ? ((InvocationTargetException) error).getTargetException() : error;
            System.err.println("SHARP_TV_ERROR=" + cause.getClass().getSimpleName() + ": " + cause.getMessage());
            status = 1;
        }
        System.exit(status);
    }
}
