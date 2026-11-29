package cn.local.sharpdevice;

import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.graphics.SurfaceTexture;
import android.hardware.Camera;
import android.hardware.Sensor;
import android.hardware.SensorEvent;
import android.hardware.SensorEventListener;
import android.hardware.SensorManager;
import android.net.LocalServerSocket;
import android.net.LocalSocket;
import android.os.BatteryManager;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.EOFException;
import java.io.InputStream;
import java.io.OutputStream;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

public final class DeviceService extends Service {
    private static final String SOCKET = "zsk.sharp.device.android.v1";
    private static final String TAG = "SharpDevice";
    private HandlerThread callbacks;
    private LocalServerSocket listener;

    @Override public IBinder onBind(Intent intent) { return null; }

    @Override public void onCreate() {
        super.onCreate();
        try {
            listener = new LocalServerSocket(SOCKET);
        } catch (Exception e) {
            Log.e(TAG, "Cannot start local device service", e);
            stopSelf();
            return;
        }
        callbacks = new HandlerThread("sharp-device-sensors");
        callbacks.start();
        final LocalServerSocket server = listener;
        new Thread(new Runnable() {
            @Override public void run() {
                while (true) {
                    try {
                        handle(server.accept());
                    } catch (Exception e) {
                        if (listener == server) Log.e(TAG, "Device listener stopped", e);
                        return;
                    }
                }
            }
        }, "sharp-device-listener").start();
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        return START_STICKY;
    }

    @Override public void onDestroy() {
        LocalServerSocket server = listener;
        listener = null;
        if (server != null) try { server.close(); } catch (Exception ignored) {}
        if (callbacks != null) callbacks.quit();
        super.onDestroy();
    }

    private static String readLine(InputStream in) throws Exception {
        ByteArrayOutputStream buffer = new ByteArrayOutputStream();
        for (int i = 0; i < 512; i++) {
            int b = in.read();
            if (b < 0) throw new EOFException();
            if (b == '\n') return buffer.toString("UTF-8");
            buffer.write(b);
        }
        throw new IllegalArgumentException("request too long");
    }

    private void handle(LocalSocket client) {
        try {
            client.setSoTimeout(2000);
            if (client.getPeerCredentials().getUid() != 0) return;
            OutputStream out = client.getOutputStream();
            JSONObject reply;
            byte[] photo = null;
            try {
                JSONObject request = new JSONObject(readLine(client.getInputStream()));
                String op = request.getString("op");
                if ("cameras".equals(op)) reply = cameras();
                else if ("sensors".equals(op)) reply = sensors();
                else if ("sensor".equals(op)) reply = sample(request.getString("name"));
                else if ("battery".equals(op)) reply = battery();
                else if ("photo".equals(op)) {
                    photo = photo(request.getString("name"));
                    reply = new JSONObject().put("bytes", photo.length);
                } else throw new IllegalArgumentException("unknown device operation");
                reply.put("ok", true);
            } catch (Exception e) {
                photo = null;
                reply = new JSONObject().put("ok", false).put("error", e.toString());
            }
            out.write((reply.toString() + "\n").getBytes("UTF-8"));
            if (photo != null) out.write(photo);
            out.flush();
        } catch (Exception e) {
            Log.w(TAG, "Device request closed", e);
        } finally {
            try { client.close(); } catch (Exception ignored) {}
        }
    }

    private JSONObject cameras() throws Exception {
        JSONArray result = new JSONArray();
        for (int id = 0; id < Camera.getNumberOfCameras(); id++) {
            Camera.CameraInfo info = new Camera.CameraInfo();
            Camera.getCameraInfo(id, info);
            result.put(new JSONObject().put("id", id)
                .put("facing", info.facing == Camera.CameraInfo.CAMERA_FACING_FRONT ? "front" : "back")
                .put("orientation", info.orientation));
        }
        return new JSONObject().put("cameras", result);
    }

    private static final String[] SENSOR_NAMES = {"light", "proximity", "acceleration",
        "gyroscope", "magnetic", "gravity", "linear-acceleration", "rotation"};
    private static final int[] SENSOR_TYPES = {Sensor.TYPE_LIGHT, Sensor.TYPE_PROXIMITY,
        Sensor.TYPE_ACCELEROMETER, Sensor.TYPE_GYROSCOPE, Sensor.TYPE_MAGNETIC_FIELD,
        Sensor.TYPE_GRAVITY, Sensor.TYPE_LINEAR_ACCELERATION, Sensor.TYPE_ROTATION_VECTOR};

    private JSONObject describe(String name, Sensor sensor) throws Exception {
        return new JSONObject().put("name", name).put("vendor", sensor.getVendor())
            .put("model", sensor.getName()).put("maximum_range", sensor.getMaximumRange())
            .put("resolution", sensor.getResolution());
    }

    private JSONObject sensors() throws Exception {
        SensorManager manager = (SensorManager) getSystemService(Context.SENSOR_SERVICE);
        JSONArray result = new JSONArray();
        for (int i = 0; i < SENSOR_NAMES.length; i++) {
            Sensor sensor = manager.getDefaultSensor(SENSOR_TYPES[i]);
            if (sensor != null) result.put(describe(SENSOR_NAMES[i], sensor));
        }
        return new JSONObject().put("sensors", result);
    }

    private JSONObject sample(String name) throws Exception {
        SensorManager manager = (SensorManager) getSystemService(Context.SENSOR_SERVICE);
        Sensor selected = null;
        for (int i = 0; i < SENSOR_NAMES.length; i++)
            if (SENSOR_NAMES[i].equals(name)) selected = manager.getDefaultSensor(SENSOR_TYPES[i]);
        if (selected == null) throw new IllegalArgumentException("sensor unavailable: " + name);
        final float[][] values = new float[1][];
        final CountDownLatch ready = new CountDownLatch(1);
        SensorEventListener observer = new SensorEventListener() {
            @Override public void onAccuracyChanged(Sensor sensor, int accuracy) {}
            @Override public void onSensorChanged(SensorEvent event) {
                if (ready.getCount() != 0) {
                    values[0] = event.values.clone();
                    ready.countDown();
                }
            }
        };
        if (!manager.registerListener(observer, selected, SensorManager.SENSOR_DELAY_NORMAL,
                new Handler(callbacks.getLooper()))) throw new IllegalStateException("sensor registration failed");
        try {
            if (!ready.await(3, TimeUnit.SECONDS)) throw new IllegalStateException("sensor read timed out");
        } finally {
            manager.unregisterListener(observer);
        }
        JSONArray readings = new JSONArray();
        for (float value : values[0]) readings.put((double) value);
        return describe(name, selected).put("values", readings);
    }

    private JSONObject battery() throws Exception {
        Intent state = registerReceiver(null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED));
        if (state == null) throw new IllegalStateException("battery state unavailable");
        int level = state.getIntExtra(BatteryManager.EXTRA_LEVEL, -1);
        int scale = state.getIntExtra(BatteryManager.EXTRA_SCALE, -1);
        if (level < 0 || scale <= 0) throw new IllegalStateException("battery level unavailable");
        return new JSONObject().put("percent", level * 100.0 / scale)
            .put("plugged", state.getIntExtra(BatteryManager.EXTRA_PLUGGED, 0) != 0)
            .put("voltage_mV", state.getIntExtra(BatteryManager.EXTRA_VOLTAGE, 0))
            .put("temperature_c", state.getIntExtra(BatteryManager.EXTRA_TEMPERATURE, 0) / 10.0);
    }

    private byte[] photo(String facing) throws Exception {
        if (!"front".equals(facing) && !"back".equals(facing))
            throw new IllegalArgumentException("camera must be front or back");
        int wanted = "front".equals(facing) ? Camera.CameraInfo.CAMERA_FACING_FRONT
                                            : Camera.CameraInfo.CAMERA_FACING_BACK;
        int selected = -1;
        for (int id = 0; id < Camera.getNumberOfCameras(); id++) {
            Camera.CameraInfo info = new Camera.CameraInfo();
            Camera.getCameraInfo(id, info);
            if (info.facing == wanted) { selected = id; break; }
        }
        if (selected < 0) throw new IllegalStateException("requested camera unavailable");
        Camera camera = Camera.open(selected);
        SurfaceTexture preview = null;
        try {
            Camera.Parameters settings = camera.getParameters();
            List<Camera.Size> sizes = settings.getSupportedPictureSizes();
            Camera.Size picture = null;
            if (sizes != null) for (Camera.Size size : sizes) {
                int pixels = size.width * size.height;
                if (pixels <= 1920000 && (picture == null || pixels > picture.width * picture.height))
                    picture = size;
            }
            if (picture != null) settings.setPictureSize(picture.width, picture.height);
            settings.setJpegQuality(82);
            List<String> flash = settings.getSupportedFlashModes();
            if (flash != null && flash.contains(Camera.Parameters.FLASH_MODE_OFF))
                settings.setFlashMode(Camera.Parameters.FLASH_MODE_OFF);
            camera.setParameters(settings);
            preview = new SurfaceTexture(0);
            camera.setPreviewTexture(preview);
            final CountDownLatch firstFrame = new CountDownLatch(1);
            camera.setOneShotPreviewCallback(new Camera.PreviewCallback() {
                @Override public void onPreviewFrame(byte[] data, Camera source) { firstFrame.countDown(); }
            });
            camera.startPreview();
            if (!firstFrame.await(2500, TimeUnit.MILLISECONDS))
                throw new IllegalStateException("camera preview timed out");
            final CountDownLatch captured = new CountDownLatch(1);
            final byte[][] jpeg = new byte[1][];
            camera.takePicture(null, null, new Camera.PictureCallback() {
                @Override public void onPictureTaken(byte[] data, Camera source) {
                    jpeg[0] = data;
                    captured.countDown();
                }
            });
            if (!captured.await(4, TimeUnit.SECONDS) || jpeg[0] == null || jpeg[0].length == 0)
                throw new IllegalStateException("camera capture returned no JPEG");
            if (jpeg[0].length > 8 * 1024 * 1024)
                throw new IllegalStateException("camera output exceeds 8 MiB");
            return jpeg[0];
        } finally {
            try { camera.release(); } finally { if (preview != null) preview.release(); }
        }
    }
}
