import java.io.*;
import java.net.*;
import java.nio.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.util.*;

/**
 * Stand-in for a Minecraft server jar, used only where the real jar cannot be downloaded.
 * Speaks the real status-ping and RCON wire protocols and reads console commands on stdin.
 * Behaviour switches are files in /data so a test can flip them at runtime:
 *   stub-hang-on-stop  ignore "stop"      stub-slow-stop  contains seconds to spend saving
 *   stub-no-start      exit 1 at startup, also inside the world
 * It also refuses to start with the server.properties entry stub-fail=true, with
 * a file plugins/bad.jar, or with the word "broken" in bukkit.yml, like a server
 * that cannot take a change.
 */
public class StubServer {
    static final Path DATA = Path.of(".");
    static volatile boolean stopping;

    static void log(String s) { System.out.println("[stub] " + s); System.out.flush(); }

    public static void main(String[] a) throws Exception {
        if (Files.exists(DATA.resolve("stub-no-start")) || Files.exists(DATA.resolve("world/stub-no-start"))) { log("FATAL: refusing to start"); System.exit(1); }
        Properties p = new Properties();
        try (InputStream in = Files.newInputStream(DATA.resolve("server.properties"))) { p.load(in); }
        if ("true".equals(p.getProperty("stub-fail")) || Files.exists(DATA.resolve("plugins/bad.jar"))
            || Files.exists(DATA.resolve("bukkit.yml")) && Files.readString(DATA.resolve("bukkit.yml")).contains("broken")) {
            log("FATAL: cannot start with these settings"); System.exit(1);
        }
        Path marker = DATA.resolve("stub-state");
        String prev = Files.exists(marker) ? Files.readString(marker).trim() : "none";
        log("previous shutdown: " + prev);
        Files.writeString(marker, "running");
        int port = Integer.parseInt(p.getProperty("server-port", "25565"));
        int rport = Integer.parseInt(p.getProperty("rcon.port", "25575"));
        String pw = p.getProperty("rcon.password", "");
        if ("true".equals(p.getProperty("enable-rcon"))) serve(rport, s -> rcon(s, pw));
        serve(port, s -> ping(s, p.getProperty("motd", "stub")));
        log("Done! game=" + port + " rcon=" + rport);
        BufferedReader r = new BufferedReader(new InputStreamReader(System.in));
        for (String l; (l = r.readLine()) != null; ) log("console> " + run(l));
        Thread.currentThread().join();
    }

    interface H { void go(Socket s) throws Exception; }

    static void serve(int port, H h) throws IOException {
        ServerSocket ss = new ServerSocket(port);
        Thread t = new Thread(() -> {
            while (true) try {
                Socket s = ss.accept();
                Thread c = new Thread(() -> { try (s) { s.setSoTimeout(15000); h.go(s); } catch (Exception e) { } });
                c.setDaemon(true); c.start();
            } catch (IOException e) { return; }
        });
        t.setDaemon(true); t.start();
    }

    static final Set<String> online = new java.util.concurrent.ConcurrentSkipListSet<>();

    static String run(String c) {
        log("command: " + c);
        if (c.startsWith("stop")) {
            if (Files.exists(DATA.resolve("stub-hang-on-stop"))) return "Stopping the server";
            if (!stopping) { stopping = true; new Thread(StubServer::shutdown).start(); }
            return "Stopping the server";
        }
        if (c.startsWith("minecraft:")) c = c.substring(10);
        String[] w = c.split(" ");
        try {
            if (c.startsWith("whitelist add")) return edit("whitelist.json", w[2], true, "Added " + w[2] + " to the whitelist");
            if (c.startsWith("whitelist remove")) return edit("whitelist.json", w[2], false, "Removed " + w[2] + " from the whitelist");
            if (w[0].equals("op")) return edit("ops.json", w[1], true, "Made " + w[1] + " a server operator");
            if (w[0].equals("deop")) return edit("ops.json", w[1], false, "Made " + w[1] + " no longer a server operator");
            if (w[0].equals("ban")) return edit("banned-players.json", w[1], true, "Banned " + w[1]);
            if (w[0].equals("pardon")) return edit("banned-players.json", w[1], false, "Unbanned " + w[1]);
        } catch (IOException e) { return "error " + e; }
        if (c.startsWith("save-all")) return "Saved the game";
        if (w[0].equals("join")) { online.add(w[1]); return ""; } // only for tests
        if (w[0].equals("kick")) return online.remove(w[1]) ? "Kicked " + w[1] : "No player was found";
        if (c.startsWith("list")) {
            StringJoiner j = new StringJoiner(", ");
            for (String s : online) j.add(c.equals("list uuids") ? s + " (" + UUID.nameUUIDFromBytes(s.getBytes()) + ")" : "[VIP] " + s);
            return "There are " + online.size() + " of a max of 20 players online: " + j;
        }
        // A world without lag: 20 ticks per second.
        if (c.endsWith("time query gametime")) {
            String end = String.valueOf(System.getenv("TYPE")).endsWith("FORGE") ? "\n" : ""; // as Forge and NeoForge do
            return "The time is " + System.nanoTime() / 50_000_000 + end;
        }
        return "";
    }

    static synchronized String edit(String file, String name, boolean add, String answer) throws IOException {
        if (name.equals("Nobody")) return "That player does not exist";
        Path f = DATA.resolve(file);
        Set<String> all = new TreeSet<>();
        if (Files.exists(f)) for (String s : Files.readString(f).split("\"name\":\"")) if (s.contains("\"}")) all.add(s.substring(0, s.indexOf('"')));
        if (add) all.add(name); else all.remove(name);
        StringJoiner j = new StringJoiner(",", "[", "]");
        for (String s : all) j.add("{\"name\":\"" + s + "\"}");
        Files.writeString(f, j.toString());
        return answer;
    }

    static void shutdown() {
        try {
            Path slow = DATA.resolve("stub-slow-stop");
            Thread.sleep(Files.exists(slow) ? 1000L * Long.parseLong(Files.readString(slow).trim()) : 500);
            Files.writeString(DATA.resolve("stub-state"), "clean");
            log("All dimensions are saved");
        } catch (Exception e) { log("shutdown error " + e); }
        System.exit(0);
    }

    static void rcon(Socket s, String pw) throws Exception {
        s.setSoTimeout(0); // like Minecraft, it lets a connection stay open without commands
        DataInputStream in = new DataInputStream(s.getInputStream());
        boolean ok = false;
        while (true) {
            int len = Integer.reverseBytes(in.readInt());
            if (len < 10 || len > 4096) return;
            byte[] b = in.readNBytes(len);
            ByteBuffer bb = ByteBuffer.wrap(b).order(ByteOrder.LITTLE_ENDIAN);
            int id = bb.getInt(), type = bb.getInt();
            String body = new String(b, 8, len - 10, StandardCharsets.UTF_8);
            if (type == 3) {
                ok = body.equals(pw) && !pw.isEmpty();
                log("rcon login ok=" + ok + " from " + s.getInetAddress().getHostAddress());
                reply(s, ok ? id : -1, 2, "");
            } else if (!ok) reply(s, -1, 2, "");
            else if (type == 2) reply(s, id, 0, run(body));
            // rcon-cli sends such a packet after each command, to find the end of the answer.
            else reply(s, id, 0, "Unknown request " + Integer.toHexString(type));
        }
    }

    static void reply(Socket s, int id, int type, String body) throws IOException {
        byte[] t = body.getBytes(StandardCharsets.UTF_8);
        ByteBuffer o = ByteBuffer.allocate(14 + t.length).order(ByteOrder.LITTLE_ENDIAN);
        o.putInt(10 + t.length).putInt(id).putInt(type).put(t).put((byte) 0).put((byte) 0);
        s.getOutputStream().write(o.array());
    }

    static int varint(InputStream in) throws IOException {
        int v = 0, sh = 0, b;
        do { b = in.read(); if (b < 0) throw new EOFException(); v |= (b & 127) << sh; sh += 7; } while ((b & 128) != 0);
        return v;
    }
    static void varint(OutputStream o, int v) throws IOException {
        while ((v & ~127) != 0) { o.write((v & 127) | 128); v >>>= 7; }
        o.write(v);
    }

    static void ping(Socket s, String motd) throws Exception {
        InputStream in = s.getInputStream();
        int proto = -1;
        while (true) {
            byte[] pkt = in.readNBytes(varint(in));
            ByteArrayInputStream p = new ByteArrayInputStream(pkt);
            int id = varint(p);
            ByteArrayOutputStream o = new ByteArrayOutputStream();
            if (id == 0 && pkt.length > 1) {
                proto = varint(p);
                String host = new String(p.readNBytes(varint(p)), StandardCharsets.UTF_8);
                if (!host.equals("localhost")) log("ping from " + s.getInetAddress().getHostAddress());
                continue;
            } else if (id == 0) {
                byte[] j = ("{\"version\":{\"name\":\"stub\",\"protocol\":" + proto + "},\"players\":{\"max\":20,\"online\":" + online.size() + "},"
                    + "\"description\":{\"text\":\"" + motd.replace("\\", "\\\\").replace("\"", "\\\"") + "\"}}").getBytes(StandardCharsets.UTF_8);
                varint(o, 0); varint(o, j.length); o.write(j);
            } else o.write(pkt);
            varint(s.getOutputStream(), o.size());
            o.writeTo(s.getOutputStream());
        }
    }
}
