package cn.local.sharpwake;

import android.media.AudioFormat;
import android.media.AudioManager;
import android.media.AudioTrack;
import android.net.LocalSocket;
import android.net.LocalSocketAddress;
import android.os.SystemClock;
import android.util.Log;
import java.io.ByteArrayOutputStream;
import java.io.DataInputStream;
import java.io.DataOutputStream;
import java.io.IOException;

final class VoiceTurn {
    static final int ENDED = 0, NORMAL = 1, LEARNING = 2;
    private static final int DIALOGUE_PROTOCOL = 0x53565032;
    private static final int ABORT_DIALOGUE = -1;
    private static final String TAG = "SharpWake";
    private static final int RATE = 16000;
    private static final int FRAME = 320;
    private static final int PCM_RATE = 24000;
    private static final int MAX_FRAME = 65536;
    private static final int BUFFERED_SECONDS = 40;
    private final LampController lamps;
    private final AmbientMeter ambient;
    private volatile boolean cancelled;
    private LocalSocket connection;

    VoiceTurn(LampController lamps, AmbientMeter ambient) {
        this.lamps = lamps;
        this.ambient = ambient;
    }

    synchronized void stop() {
        cancelled = true;
        if (connection != null) {
            try { connection.close(); } catch (IOException ignored) {}
        }
    }

    byte[] record(long idleTimeoutMs) throws IOException {
        Microphone mic = new Microphone();
        try {
            Log.i(TAG, "COMMAND_LISTENING");
            return captureCommand(mic, idleTimeoutMs);
        } finally {
            mic.close();
            ambient.pause();
        }
    }

    private byte[] captureCommand(Microphone mic, long idleTimeoutMs) {
        short[][] leadIn = new short[12][FRAME];
        int[] lengths = new int[leadIn.length];
        short[] frame = new short[FRAME];
        ByteArrayOutputStream audio = new ByteArrayOutputStream(65536);
        int cursor = 0, included = 0, onset = 0, silence = 0, voice = 0;
        boolean speaking = false;
        boolean listeningShown = false;
        double floor = 17;
        long start = SystemClock.elapsedRealtime();
        long deadline = start + idleTimeoutMs;
        while (!cancelled && SystemClock.elapsedRealtime() < deadline) {
            int n = mic.read(frame);
            if (n <= 0) {
                if (n < 0) {
                    ambient.pause();
                    if (!speaking) cursor = included = onset = 0;
                }
                continue;
            }
            double rms = volume(frame, n);
            if (!listeningShown) {
                VoiceDisplay.listening();
                lamps.set(LampController.CAPTURE);
                listeningShown = true;
            }
            VoiceDisplay.level(rms);
            boolean audible = rms >= Math.max(25, floor * 2.4);
            if (!speaking) {
                if (!audible) floor = Math.max(8, floor * 0.94 + rms * 0.06);
                System.arraycopy(frame, 0, leadIn[cursor], 0, n);
                lengths[cursor] = n;
                cursor = (cursor + 1) % leadIn.length;
                included = Math.min(included + 1, leadIn.length);
                onset = audible ? onset + n : 0;
                if (onset >= FRAME * 3) {
                    speaking = true;
                    deadline = SystemClock.elapsedRealtime() + BUFFERED_SECONDS * 1000L - 240;
                    voice = onset;
                    int oldest = (cursor - included + leadIn.length) % leadIn.length;
                    for (int k = 0; k < included; k++) {
                        int index = (oldest + k) % leadIn.length;
                        writePCM(audio, leadIn[index], lengths[index]);
                    }
                }
            } else {
                writePCM(audio, frame, n);
                if (audible) voice += n;
                silence = audible ? 0 : silence + n;
                if (silence >= RATE * 9 / 10) break;
            }
        }
        if (cancelled || voice < RATE / 5) return null;
        byte[] pcm = audio.toByteArray();
        int retained = Math.min(RATE * BUFFERED_SECONDS * 2,
                pcm.length - Math.max(0, silence - RATE / 5) * 2);
        byte[] result = new byte[retained];
        System.arraycopy(pcm, 0, result, 0, retained);
        return result;
    }

    private double volume(short[] frame, int size) {
        double sum = 0, square = 0;
        for (int i = 0; i < size; i++) {
            sum += frame[i];
            square += (double) frame[i] * frame[i];
        }
        ambient.add(square / size, size);
        return Math.sqrt(Math.max(0, square / size - (sum / size) * (sum / size)));
    }

    private static void writePCM(ByteArrayOutputStream audio, short[] frame, int size) {
        for (int i = 0; i < size; i++) {
            audio.write(frame[i] & 255);
            audio.write((frame[i] >>> 8) & 255);
        }
    }

    private static void header(DataOutputStream output, long dialogue, int size) throws IOException {
        output.writeInt(DIALOGUE_PROTOCOL);
        output.writeLong(dialogue);
        output.writeInt(size);
    }

    static void finishLearning(long dialogue) {
        LocalSocket socket = new LocalSocket();
        try {
            socket.connect(new LocalSocketAddress("zsk.sharp.voice.v1"));
            socket.setSoTimeout(1000);
            DataOutputStream output = new DataOutputStream(socket.getOutputStream());
            header(output, dialogue, ABORT_DIALOGUE);
            output.flush();
            DataInputStream input = new DataInputStream(socket.getInputStream());
            input.readUnsignedByte();
            input.readInt();
        } catch (IOException ignored) {
        } finally {
            try { socket.close(); } catch (IOException ignored) {}
        }
    }

    int exchange(byte[] pcm, boolean play, long dialogue) throws IOException {
        LocalSocket socket = new LocalSocket();
        synchronized (this) {
            if (cancelled) { socket.close(); return ENDED; }
            connection = socket;
        }
        AudioTrack speaker = null;
        int written = 0;
        int minimum = AudioTrack.getMinBufferSize(PCM_RATE, AudioFormat.CHANNEL_OUT_MONO,
                AudioFormat.ENCODING_PCM_16BIT);
        long start = SystemClock.elapsedRealtime();
        try {
            socket.connect(new LocalSocketAddress("zsk.sharp.voice.v1"));
            socket.setSoTimeout(65000);
            DataOutputStream out = new DataOutputStream(socket.getOutputStream());
            header(out, dialogue, pcm.length);
            out.write(pcm);
            out.flush();
            DataInputStream input = new DataInputStream(socket.getInputStream());
            boolean playing = false;
            int next = NORMAL;
            byte[] buffer = new byte[MAX_FRAME];
            while (!cancelled) {
                int kind = input.readUnsignedByte(), count = input.readInt();
                if (count < 0 || count > MAX_FRAME) throw new IOException("voice frame length");
                input.readFully(buffer, 0, count);
                if (kind == 2 && count == 0) {
                    if (speaker != null && !playing) {
                        speaker.play();
                        VoiceDisplay.speaking();
                        lamps.set(LampController.PLAYBACK);
                    }
                    if (speaker != null) awaitPlayback(speaker, written / 2);
                    Log.i(TAG, "TURN_DONE pcm_bytes=" + written + " ms=" + (SystemClock.elapsedRealtime() - start));
                    return next;
                }
                if (kind == 4 && count == 0) return ENDED;
                if (kind == 5 && count == 1 && (buffer[0] == LEARNING || buffer[0] == ENDED)) {
                    next = buffer[0];
                    continue;
                }
                if (kind == 3) throw new IOException("voice gateway returned an error");
                if (kind != 1 || count == 0 || (count & 1) != 0) throw new IOException("voice frame type");
                if (written == 0) {
                    Log.i(TAG, "FIRST_AUDIO ms=" + (SystemClock.elapsedRealtime() - start));
                    if (play) {
                        if (minimum <= 0) throw new IOException("playback format");
                        speaker = new AudioTrack(AudioManager.STREAM_MUSIC, PCM_RATE,
                                AudioFormat.CHANNEL_OUT_MONO, AudioFormat.ENCODING_PCM_16BIT,
                                Math.max(minimum * 2, 9600), AudioTrack.MODE_STREAM);
                        if (speaker.getState() != AudioTrack.STATE_INITIALIZED)
                            throw new IOException("playback initialization");
                    }
                }
                if (speaker != null) {
                    int offset = 0;
                    while (offset < count && !cancelled) {
                        int cap = playing ? count - offset : Math.min(count - offset, 4800 - (written + offset));
                        if (cap > 0) {
                            int n = speaker.write(buffer, offset, cap);
                            if (n <= 0) throw new IOException("speaker write");
                            offset += n;
                        }
                        if (!playing && written + offset >= 4800) {
                            speaker.play();
                                VoiceDisplay.speaking();
                            lamps.set(LampController.PLAYBACK);
                            playing = true;
                        }
                    }
                }
                written += count;
            }
            return ENDED;
        } finally {
            socket.close();
            synchronized (this) { connection = null; }
            if (speaker != null) speaker.release();
        }
    }

    private void awaitPlayback(AudioTrack speaker, int frames) {
        long deadline = SystemClock.elapsedRealtime() + 1500
                + Math.max(0, frames - speaker.getPlaybackHeadPosition()) * 1000L / PCM_RATE;
        while (!cancelled && speaker.getPlaybackHeadPosition() < frames
                && SystemClock.elapsedRealtime() < deadline) {
            SystemClock.sleep(25);
        }
    }
}
