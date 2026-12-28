package craftmatrix.lobby;

import com.google.gson.Gson;
import com.google.gson.JsonParseException;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.NoSuchFileException;
import java.nio.file.Path;
import java.nio.file.attribute.FileTime;
import java.util.ArrayList;
import java.util.List;

/** The servers behind the proxy. CraftMatrix writes them to a file, and replaces it after every change. */
final class ServerList {
    /** One server. Its name can change, but its id stays. */
    record Server(String id, String name, String state) {
        boolean open() {
            return state.equals("online");
        }
    }

    private static final class Content {
        List<Entry> servers;
    }

    private static final class Entry {
        String id;
        String name;
        String state;
    }

    private final Path file;
    private FileTime read;

    ServerList(Path file) {
        this.file = file;
    }

    /** Returns the list if the file is new since the last call, and otherwise null. */
    List<Server> next() throws IOException {
        FileTime now;
        String text;
        try {
            now = Files.getLastModifiedTime(file);
            if (now.equals(read)) {
                return null;
            }
            text = Files.readString(file);
        } catch (NoSuchFileException e) {
            return null; // CraftMatrix has not sent it yet
        }
        read = now; // a broken file is not read again until it is replaced
        return parse(text);
    }

    static List<Server> parse(String text) throws IOException {
        Content content;
        try {
            content = new Gson().fromJson(text, Content.class);
        } catch (JsonParseException e) {
            throw new IOException("servers.json is damaged", e);
        }
        if (content == null || content.servers == null) {
            throw new IOException("servers.json has no list of servers");
        }
        List<Server> out = new ArrayList<>();
        for (Entry e : content.servers) {
            if (e != null && e.id != null && e.name != null) {
                out.add(new Server(e.id, e.name, e.state == null ? "offline" : e.state));
            }
        }
        return out;
    }
}
