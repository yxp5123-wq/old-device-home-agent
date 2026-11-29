package cn.local.sharpwake;

import android.app.*;
import android.content.*;
import android.media.*;
import android.os.*;
import android.util.Log;
import edu.cmu.pocketsphinx.*;
import java.io.*;

public final class WakeService extends Service {
    private static final String TAG = "SharpWake";
    private static final int RATE = 16000;
    private volatile boolean stopping;
    private Thread worker;
    private PowerManager.WakeLock wakeLock;
    private File model;
    private String selectedThreshold;
    private String selectedPhonePenalty;
    private Decoder decoder;
    private Config config;
    private boolean conversation;
    private long dashboardOwner;
    private AmbientMeter ambient;
    private VoiceTurn turn;
    private final LampController lamps = new LampController();
    private KeyguardManager.KeyguardLock dialogueKeyguard;

    @Override public IBinder onBind(Intent intent) { return null; }
    @Override public int onStartCommand(Intent intent, int flags, int id) {
        String action = intent == null ? "STOP" : intent.getAction();
        long session = intent == null ? 0L : intent.getLongExtra("dashboard_session", 0L);
        if ("DASHBOARD_RELEASE".equals(action)) {
            if (worker == null || (dashboardOwner != 0L && dashboardOwner == session)) {
                if (dashboardOwner != 0L) Log.i(TAG, "Dashboard released voice listening");
                stopping = true;
                stopSelf();
            }
            return START_NOT_STICKY;
        }
        if ("STOP".equals(action)) {
            if (dashboardOwner != 0L) {
                getSharedPreferences("dashboard-voice", MODE_PRIVATE).edit()
                        .putLong("paused_session", dashboardOwner).apply();
            }
            stopping = true;
            stopSelf();
            return START_NOT_STICKY;
        }
        final boolean fromDashboard = "DASHBOARD_ENSURE".equals(action);
        if (fromDashboard && (session <= 0L || session == getSharedPreferences(
                "dashboard-voice", MODE_PRIVATE).getLong("paused_session", 0L))) {
            if (worker == null) stopSelf();
            return START_NOT_STICKY;
        }
        if (worker != null) {
            if (fromDashboard && dashboardOwner != 0L) dashboardOwner = session;
            if ("LISTEN".equals(action) || "DIALOGUE".equals(action)) dashboardOwner = 0L;
            return START_NOT_STICKY;
        }
        dashboardOwner = fromDashboard ? session : 0L;
        if (fromDashboard) Log.i(TAG, "Dashboard requested voice listening");
        ambient = new AmbientMeter(this);
        final boolean probe = "PROBE".equals(action);
        final boolean displayProbe = "PROBE_DISPLAY".equals(action);
        conversation = fromDashboard || "DIALOGUE".equals(action);
        selectedThreshold = intent.getStringExtra("threshold");
        selectedPhonePenalty = intent.getStringExtra("penalty");
        Intent stop = new Intent(this, WakeService.class).setAction("STOP");
        PendingIntent stopAction = PendingIntent.getService(this, 0, stop, PendingIntent.FLAG_UPDATE_CURRENT);
        Notification notification = new Notification.Builder(this)
            .setSmallIcon(android.R.drawable.ic_btn_speak_now).setContentTitle("夏普语音唤醒")
            .setContentText(probe || displayProbe ? "正在检查语音功能" : "等待“你好夏普”，点此停止")
            .setOngoing(true).setContentIntent(stopAction).build();
        startForeground(1, notification);
        wakeLock = ((PowerManager)getSystemService(POWER_SERVICE)).newWakeLock(
                PowerManager.PARTIAL_WAKE_LOCK, "SharpWake:local");
        wakeLock.acquire();
        worker = new Thread(new Runnable() {
            @Override public void run() {
                try {
                    if (displayProbe) {
                        probeDisplay();
                    } else {
                        prepare();
                        if (probe) probeSamples(); else {
                            if (conversation) lamps.set(LampController.STANDBY);
                            listen();
                        }
                    }
                } catch (Throwable e) {
                    Log.e(TAG, "FAILED", e);
                } finally {
                    lamps.close();
                    releaseDialogueKeyguard();
                    if (decoder != null) decoder.delete();
                    if (config != null) config.delete();
                    if (wakeLock.isHeld()) wakeLock.release();
                    stopForeground(true);
                    stopSelf();
                }
            }
        }, "offline-wake");
        worker.start();
        return START_NOT_STICKY;
    }
    @Override public void onDestroy() {
        stopping = true;
        synchronized (this) { if (turn != null) turn.stop(); }
        VoiceDisplay.hide();
        super.onDestroy();
    }

    private void copyAsset(String name, File to) throws IOException {
        File temp = new File(to.getParentFile(), to.getName()+".part");
        InputStream in = getAssets().open(name);
        try {
            FileOutputStream out = new FileOutputStream(temp);
            try {
                byte[] buf = new byte[32768];
                int n;
                while ((n=in.read(buf)) != -1) out.write(buf, 0, n);
            } finally { out.close(); }
        } finally { in.close(); }
        if (!temp.renameTo(to)) throw new IOException("install asset " + name);
    }
    private void prepare() throws Exception {
        System.loadLibrary("pocketsphinx_jni");
        model = new File(getFilesDir(), "acoustic");
        if (!model.isDirectory() && !model.mkdir()) throw new IOException("model directory");
        for (String file : getAssets().list("model")) copyAsset("model/"+file,new File(model,file));
        copyAsset("reply.wav",new File(getFilesDir(),"reply.wav"));
        config = Decoder.defaultConfig();
        config.setString("-hmm",model.getPath());
        config.setString("-dict",new File(model,"wake.dict").getPath());
        config.setString("-kws",new File(model,"wake.kws").getPath());
        config.setFloat("-kws_threshold", selectedThreshold == null ? THRESHOLD : Double.parseDouble(selectedThreshold));
        config.setFloat("-kws_plp", selectedPhonePenalty == null ? PHONE_PENALTY : Double.parseDouble(selectedPhonePenalty));
        config.setFloat("-beam", 1e-230);
        config.setInt("-kws_delay", 1);
        config.setString("-logfn","/dev/null");
        config.setFloat("-samprate",RATE);
        decoder = new Decoder(config);
    }
    private static final int MIN_WAKE_FRAMES = 60;
    private static final int MAX_WAKE_START_FRAME = 28;
    private static final int MAX_WAKE_END_LAG = 22;
    private int frameCount;
    private int longestWake;
    private int decodedWakeSamples;
    private int wakeEndLag;
    private boolean advance(short[] buffer,int count) {
        if (decoder.processRaw(buffer,count,false,false)<0) throw new IllegalStateException("decoder input");
        decodedWakeSamples += count;
        if ((++frameCount % 2) != 0) return false;
        Hypothesis hypothesis=decoder.hyp();
        if (hypothesis == null) return false;
        hypothesis.delete();
        SegmentList list=decoder.seg();
        if (list == null) return false;
        boolean found=false;
        for (Segment part : list) {
            String word=part.getWord();
            if ("wake".equals(word)||"wake_sandhi".equals(word)) {
                int start = part.getStartFrame();
                int end = part.getEndFrame();
                int span = end - start;
                int lag = decodedWakeSamples / (RATE / 100) - end;
                longestWake = Math.max(longestWake, span);
                if (span >= MIN_WAKE_FRAMES && start <= MAX_WAKE_START_FRAME
                        && lag >= 0 && lag <= MAX_WAKE_END_LAG) {
                    found = true;
                    wakeEndLag = lag;
                }
            }
            part.delete();
        }
        list.delete();
        return found;
    }
    // Only decode a new foreground utterance. A previous hypothesis must never
    // be accepted just because another noise arrives later.
    private final class SpeechGate {
        static final int FRAME = 320;
        private final short[][] history = new short[10][FRAME];
        private final int[] lengths = new int[history.length];
        private int next, filled, onset, quiet, voiced, elapsed, cooldown;
        private boolean active, rearming;
        private double floor = 65;
        private double low = Double.MAX_VALUE, peak;
        private int candidates, segments;
        private double gain = 1;
        private int intervalPeak;
        private final short[] normalized = new short[FRAME];

        // Amplify only the decoder copy. Keep foreground/noise tests in raw
        // sample units and retain a constant gain throughout each utterance.
        private boolean decode(short[] samples, int count) {
            if (gain <= 1) return advance(samples, count);
            for (int i=0;i<count;i++) {
                int value=(int)Math.round(samples[i]*gain);
                normalized[i]=(short)Math.max(-32768,Math.min(32767,value));
            }
            return advance(normalized,count);
        }

        private double lastMeanSquare;
        private double level(short[] b,int n) {
            double sum=0, sq=0;
            for (int i=0;i<n;i++) { sum+=b[i]; sq+=(double)b[i]*b[i]; }
            lastMeanSquare=sq/n;
            double mean=sum/n;
            return Math.sqrt(Math.max(0,sq/n-mean*mean));
        }
        private void remember(short[] b,int n) {
            System.arraycopy(b,0,history[next],0,n); lengths[next]=n;
            next=(next+1)%history.length; if(filled<history.length) filled++;
        }
        private void forgetFrames() {
            next=filled=onset=quiet=voiced=elapsed=0;
            low=Double.MAX_VALUE; peak=0;
        }
        void close() {
            if(active) {
                decoder.endUtt(); active=false;
                if (elapsed>=RATE/5) Log.d(TAG, "SEGMENT rms_peak="+(int)peak
                        +" voiced_ms="+(voiced*1000/RATE)+" gain="+(int)gain
                        +" whole_frames="+longestWake);
            }
            forgetFrames();
        }
        void afterReply() {
            close();
            cooldown=RATE*2; rearming=true;
        }
        boolean feed(short[] b,int n) {
            double rms=level(b,n);
            intervalPeak=Math.max(intervalPeak,(int)rms);
            double trigger=Math.max(32,floor*2.45);
            double release=Math.max(21,floor*1.65);
            if(!active && rms<trigger) {
                double alpha=rms<floor ? 0.045 : 0.008;
                floor=Math.max(12,Math.min(2000, floor+alpha*(rms-floor)));
            }
            if(rearming) {
                if(cooldown>0) {cooldown-=n; return false;}
                quiet=rms<release ? quiet+n : 0;
                if(quiet>=RATE*6/10) {rearming=false;forgetFrames();}
                return false;
            }
            boolean match=false;
            if(!active) {
                remember(b,n);
                onset=rms>=trigger ? onset+n : 0;
                if(onset<FRAME*2) return false;
                double onsetPeak=rms;
                for(int i=0;i<filled;i++) onsetPeak=Math.max(onsetPeak,level(history[i],lengths[i]));
                gain=Math.min(20,Math.max(1,950/Math.max(1,onsetPeak)));
                longestWake=0;
                decoder.startStream(); decoder.startUtt(); active=true; frameCount=0; decodedWakeSamples=0; segments++;
                int first=(next-filled+history.length)%history.length;
                for(int i=0;i<filled;i++) {
                    int slot=(first+i)%history.length;
                    decode(history[slot],lengths[slot]);
                }
                voiced=onset; elapsed=onset;
            } else {
                match=decode(b,n);
                if(rms>=trigger) voiced+=n;
                elapsed+=n;
            }
            peak=Math.max(rms,peak);
            if(rms>=release) low=Math.min(low,rms);
            quiet=rms<release ? quiet+n : 0;
            if(match) candidates++;
            // Require a fresh, modulated foreground voice spanning the phrase.
            if(match && elapsed>=RATE*45/100 && voiced>=RATE*24/100
                    && peak>=Math.max(75,floor*4) && peak>=low*1.65 && quiet<RATE/4) {
                afterReply(); return true;
            }
            if(quiet>=RATE/2 || elapsed>=RATE*8) close();
            return false;
        }
        String metrics() {
            return " candidates="+candidates+" noise_rms="+(int)floor+" segments="+segments+" recent_peak="+intervalPeak;
        }
        void resetPeak() {intervalPeak=0;}
    }

    private void probeSamples() throws Exception {
        for (String name : getAssets().list("probe")) {
            ByteArrayOutputStream bytes = new ByteArrayOutputStream();
            InputStream in=getAssets().open("probe/"+name);
            byte[] chunk=new byte[4096]; int count;
            try { while ((count=in.read(chunk))!=-1) bytes.write(chunk,0,count); } finally { in.close(); }
            byte[] raw=bytes.toByteArray(); short[] frame=new short[320];
            int hits=0; SpeechGate gate=new SpeechGate();
            long start=SystemClock.elapsedRealtime();
            for (int i=0;i+1<raw.length;) {
                int n=Math.min(frame.length,(raw.length-i)/2);
                for (int j=0;j<n;j++,i+=2) frame[j]=(short)((raw[i]&255)|(raw[i+1]<<8));
                if (gate.feed(frame,n)) hits++;
            }
            gate.close();
            Log.i(TAG,"PROBE " + name + " hits=" + hits + " audio_ms=" + raw.length/32
                    + " decode_ms=" + (SystemClock.elapsedRealtime()-start));
        }
        Log.i(TAG,"PROBE_DONE");
    }
    private void listen() throws Exception {
        SpeechGate gate=new SpeechGate();
        int hits=0; long reviewed=0;
        Log.i(TAG,"LISTENING mode=" + (conversation ? "dialogue" : "offline"));
        try {
            while(!stopping) {
                Microphone mic=new Microphone();
                boolean hit=false;
                try {
                    short[] buf=new short[SpeechGate.FRAME];
                    while(!stopping && !hit) {
                        int n=mic.read(buf);
                        if(n<0) {
                            gate.close();
                            ambient.pause();
                        }
                        if(n<=0) continue;
                        hit=gate.feed(buf,n); reviewed+=n;
                        ambient.add(gate.lastMeanSquare, n);
                        if(reviewed>=RATE*10) { Log.i(TAG,"ACTIVE hits="+hits+gate.metrics()); gate.resetPeak(); reviewed=0; }
                    }
                } finally {
                    mic.close();
                    ambient.pause();
                }
                if(hit && !stopping) {
                    Log.i(TAG,"WAKE "+(++hits)+gate.metrics()
                            +" whole_frames="+longestWake+" match_lag_frames="+wakeEndLag);
                    if (conversation) runDialogue();
                    else playReply();
                }
            }
        } finally { gate.close(); }
    }
    private void runDialogue() {
        showDialogue();
        long dialogue = SystemClock.elapsedRealtimeNanos() + 1;
        boolean usedLearning = false;
        try {
            boolean followUp = false;
            int mode = VoiceTurn.NORMAL;
            while (!stopping) {
                mode = answerCommand(followUp, mode == VoiceTurn.LEARNING, dialogue);
                if (mode == VoiceTurn.ENDED) break;
                usedLearning |= mode == VoiceTurn.LEARNING;
                followUp = true;
            }
        } finally {
            if (usedLearning) VoiceTurn.finishLearning(dialogue);
            endDialogue();
        }
    }

    private void showDialogue() {
        KeyguardManager guard = (KeyguardManager)getSystemService(KEYGUARD_SERVICE);
        if (!guard.isKeyguardSecure()) {
            try {
                dialogueKeyguard = guard.newKeyguardLock("SharpWake:dialogue");
                dialogueKeyguard.disableKeyguard();
            } catch (SecurityException e) {
                dialogueKeyguard = null;
                Log.w(TAG, "DISPLAY_KEYGUARD " + e.getMessage());
            }
        }
        VoiceDisplay.show(this);
        lamps.set(LampController.WHITE);
    }

    private void releaseDialogueKeyguard() {
        if (dialogueKeyguard != null) {
            dialogueKeyguard.reenableKeyguard();
            dialogueKeyguard = null;
        }
    }

    private void endDialogue() {
        if (!stopping) {
            VoiceDisplay.ended();
            lamps.set(LampController.WHITE);
            SystemClock.sleep(240);
            PowerManager power = (PowerManager)getSystemService(POWER_SERVICE);
            Log.i(TAG, "DIALOGUE_ENDED screen_on=" + power.isScreenOn());
            lamps.set(LampController.OFF);
        }
        VoiceDisplay.hide();
        releaseDialogueKeyguard();
        if (!stopping) {
            SystemClock.sleep(120);
            lamps.set(LampController.STANDBY);
        }
    }

    private void probeDisplay() {
        showDialogue();
        try {
            SystemClock.sleep(600);
            VoiceDisplay.listening();
            VoiceDisplay.level(320);
            lamps.set(LampController.CAPTURE);
            SystemClock.sleep(1100);
            VoiceDisplay.speaking();
            lamps.set(LampController.PLAYBACK);
            SystemClock.sleep(2100);
        } finally {
            endDialogue();
        }
    }

    private int answerCommand(boolean followUp, boolean learning, long dialogue) {
        VoiceTurn current = new VoiceTurn(lamps, ambient);
        synchronized (this) {
            if (stopping) return VoiceTurn.ENDED;
            turn = current;
        }
        try {
            int waitMillis = learning ? 30000 : (followUp ? 12000 : 6000);
            byte[] audio = current.record(waitMillis);
            if (audio != null && !stopping) {
                VoiceDisplay.processing();
                lamps.set(LampController.WHITE);
                Log.i(TAG, "COMMAND_CAPTURED ms=" + audio.length / 32);
                return current.exchange(audio, true, dialogue);
            } else if (!stopping) {
                Log.i(TAG, "COMMAND_TIMEOUT");
                if (followUp) current.exchange(new byte[0], true, dialogue);
            }
        } catch (IOException e) {
            if (!stopping) Log.w(TAG, "COMMAND_FAILED " + e.getMessage());
        } finally {
            current.stop();
            synchronized (this) { turn = null; }
        }
        return VoiceTurn.ENDED;
    }

    private void playReply() throws Exception {
        MediaPlayer p=new MediaPlayer();
        try {
            p.setAudioStreamType(AudioManager.STREAM_MUSIC);
            p.setDataSource(new File(getFilesDir(),"reply.wav").getPath());
            p.prepare(); p.start();
            if (conversation) VoiceDisplay.speaking();
            long end=SystemClock.elapsedRealtime()+p.getDuration()+1500;
            while (!stopping && p.isPlaying() && SystemClock.elapsedRealtime()<end) SystemClock.sleep(25);
            if (!stopping && !p.isPlaying()) Log.i(TAG,"REPLIED");
            if (!conversation) SystemClock.sleep(150);
        } finally { p.release(); }
    }
    private static final double THRESHOLD = 1e-50;
    private static final double PHONE_PENALTY = 1e-12;
}
