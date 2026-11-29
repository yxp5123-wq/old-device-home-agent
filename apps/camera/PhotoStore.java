package cn.local.sharpcamera;

import java.io.File;
import java.io.FileOutputStream;
import java.io.FilenameFilter;
import java.io.IOException;
import java.text.SimpleDateFormat;
import java.util.Arrays;
import java.util.Collections;
import java.util.Date;
import java.util.Locale;

final class PhotoStore {
    private static final String SHARED_DIRECTORY = "/data/zsk-smart-speaker/photos";
    private final File directory;

    PhotoStore(File directory) {
        this.directory = directory;
    }

    static PhotoStore shared() {
        return new PhotoStore(new File(SHARED_DIRECTORY));
    }

    File save(byte[] jpeg) throws IOException {
        if (jpeg == null || jpeg.length < 4 || (jpeg[0] & 255) != 255 || (jpeg[1] & 255) != 216)
            throw new IOException("相机没有返回有效照片");
        if (!directory.isDirectory() || !directory.canWrite())
            throw new IOException("共享照片目录还没有就绪");
        String time = new SimpleDateFormat("yyyyMMdd-HHmmss-SSS", Locale.US).format(new Date());
        File output = new File(directory, time + ".jpg");
        for (int suffix = 1; output.exists(); suffix++)
            output = new File(directory, time + "-" + suffix + ".jpg");
        File pending = File.createTempFile("photo-", ".pending", directory);
        try {
            FileOutputStream stream = new FileOutputStream(pending);
            try {
                stream.write(jpeg);
                stream.getFD().sync();
            } finally {
                stream.close();
            }
            if (!pending.setReadable(true, false))
                throw new IOException("无法授权 Agent 读取照片");
            if (!pending.renameTo(output)) throw new IOException("照片未能保存到本机");
            return output;
        } finally {
            if (pending.exists()) pending.delete();
        }
    }

    File[] list() {
        File[] photos = directory.listFiles(new FilenameFilter() {
            @Override public boolean accept(File root, String name) {
                return name.endsWith(".jpg");
            }
        });
        if (photos == null) return new File[0];
        Arrays.sort(photos, Collections.reverseOrder());
        return photos;
    }
}
