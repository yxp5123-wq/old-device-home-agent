package cn.local.sharpwake;

import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.os.SystemClock;
import android.util.Log;
import java.io.Closeable;
import java.io.IOException;

final class Microphone implements Closeable {
    static final int RATE = 16000;
    private static final int REOPEN = -1;
    private static final int RETRY_BACKOFF_MS = 500;
    private AudioRecord recorder;
    private int emptyReads;
    private long nextOpen;
    private boolean opened;

    int read(short[] frame) {
        if (recorder == null) {
            if (SystemClock.elapsedRealtime() < nextOpen) {
                SystemClock.sleep(25);
                return 0;
            }
            if (!open()) return REOPEN;
        }
        int count;
        try {
            count = recorder.read(frame, 0, frame.length);
        } catch (IllegalStateException e) {
            count = AudioRecord.ERROR_INVALID_OPERATION;
        }
        if (count > 0) {
            emptyReads = 0;
            if (!opened) {
                opened = true;
                Log.i("SharpWake", "MIC_ACTIVE");
            }
            return count;
        }
        if (count == 0 && ++emptyReads < 5) {
            SystemClock.sleep(20);
            return 0;
        }
        reconnect(count);
        return REOPEN;
    }

    private boolean open() {
        int minimum = AudioRecord.getMinBufferSize(
                RATE, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
        try {
            if (minimum <= 0) throw new IOException("input format");
            recorder = new AudioRecord(MediaRecorder.AudioSource.MIC, RATE, AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT, Math.max(8192, minimum * 2));
            if (recorder.getState() != AudioRecord.STATE_INITIALIZED)
                throw new IOException("initialization");
            recorder.startRecording();
            if (recorder.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING)
                throw new IOException("start");
            emptyReads = 0;
            return true;
        } catch (IOException | RuntimeException e) {
            reconnect(AudioRecord.ERROR_INVALID_OPERATION);
            return false;
        }
    }

    private void reconnect(int reason) {
        close();
        nextOpen = SystemClock.elapsedRealtime() + RETRY_BACKOFF_MS;
        Log.w("SharpWake", "MIC_REOPEN reason=" + reason);
    }

    @Override public void close() {
        AudioRecord old = recorder;
        recorder = null;
        opened = false;
        if (old == null) return;
        try {
            if (old.getRecordingState() == AudioRecord.RECORDSTATE_RECORDING) old.stop();
        } catch (IllegalStateException ignored) {
        } finally {
            old.release();
        }
    }
}
