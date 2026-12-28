package craftmatrix.lobby;

import com.google.common.io.ByteArrayDataInput;
import com.google.common.io.ByteArrayDataOutput;
import com.google.common.io.ByteStreams;
import java.util.HashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import org.bukkit.Bukkit;
import org.bukkit.entity.Player;
import org.bukkit.plugin.Plugin;
import org.bukkit.plugin.messaging.PluginMessageListener;

/** Talks to Velocity, which answers on the channel of BungeeCord. Every message needs a player to travel with. */
final class Proxy implements PluginMessageListener {
    private static final String CHANNEL = "BungeeCord";
    /** So many questions without an answer mean that the channel is off. */
    private static final int PATIENCE = 4;

    private final Plugin plugin;
    private final Map<String, Integer> players = new HashMap<>();
    private int unanswered;
    private boolean answered;

    Proxy(Plugin plugin) {
        this.plugin = plugin;
        Bukkit.getMessenger().registerOutgoingPluginChannel(plugin, CHANNEL);
        Bukkit.getMessenger().registerIncomingPluginChannel(plugin, CHANNEL, this);
    }

    void send(Player player, String server) {
        ByteArrayDataOutput out = ByteStreams.newDataOutput();
        out.writeUTF("Connect");
        out.writeUTF(server);
        player.sendPluginMessage(plugin, CHANNEL, out.toByteArray());
    }

    void askForPlayers(Player through, List<String> servers) {
        if (servers.isEmpty()) {
            return;
        }
        for (String server : servers) {
            ByteArrayDataOutput out = ByteStreams.newDataOutput();
            out.writeUTF("PlayerCount");
            out.writeUTF(server);
            through.sendPluginMessage(plugin, CHANNEL, out.toByteArray());
        }
        unanswered++;
    }

    @Override
    public void onPluginMessageReceived(String channel, Player player, byte[] message) {
        ByteArrayDataInput in = ByteStreams.newDataInput(message);
        try {
            if (in.readUTF().equals("PlayerCount")) {
                String server = in.readUTF();
                players.put(server.toLowerCase(Locale.ROOT), in.readInt());
                answered = true;
                unanswered = 0;
            }
        } catch (IllegalStateException e) {
            // Something else that is shorter. It is not for us.
        }
    }

    /** How many players are on a server, or null if that is not known. */
    Integer players(String server) {
        return unanswered >= PATIENCE ? null : players.get(server.toLowerCase(Locale.ROOT));
    }

    /** Whether the proxy answers. It is null until that is known. */
    Boolean answers() {
        return unanswered >= PATIENCE ? Boolean.FALSE : answered ? Boolean.TRUE : null;
    }
}
