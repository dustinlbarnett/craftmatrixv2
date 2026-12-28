package craftmatrix.lobby;

import com.google.gson.GsonBuilder;
import craftmatrix.lobby.ServerList.Server;
import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.util.ArrayList;
import java.util.Comparator;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.logging.Level;
import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.format.NamedTextColor;
import net.kyori.adventure.text.format.TextDecoration;
import org.bukkit.Bukkit;
import org.bukkit.Location;
import org.bukkit.Material;
import org.bukkit.block.Block;
import org.bukkit.command.Command;
import org.bukkit.command.CommandSender;
import org.bukkit.configuration.InvalidConfigurationException;
import org.bukkit.configuration.file.YamlConfiguration;
import org.bukkit.entity.Player;
import org.bukkit.event.EventHandler;
import org.bukkit.event.EventPriority;
import org.bukkit.event.Listener;
import org.bukkit.event.block.BlockBreakEvent;
import org.bukkit.event.block.BlockExplodeEvent;
import org.bukkit.event.block.BlockPhysicsEvent;
import org.bukkit.event.block.BlockPlaceEvent;
import org.bukkit.event.entity.CreatureSpawnEvent;
import org.bukkit.event.entity.EntityExplodeEvent;
import org.bukkit.event.entity.EntityPortalEvent;
import org.bukkit.event.player.PlayerJoinEvent;
import org.bukkit.event.player.PlayerMoveEvent;
import org.bukkit.event.player.PlayerPortalEvent;
import org.bukkit.event.player.PlayerQuitEvent;
import org.bukkit.plugin.java.JavaPlugin;

/** Portals in a lobby that follow the servers behind its proxy. */
public final class LobbyPlugin extends JavaPlugin implements Listener {
    /** How long someone who was sent off, or has just joined, is not sent off again. */
    private static final long PAUSE_MS = 3000;
    private static final int REACH = 32;

    private final List<Spot> spots = new ArrayList<>();
    private final Map<UUID, Long> pauses = new HashMap<>();
    private List<Server> servers = List.of();
    private ServerList list;
    private Proxy proxy;
    private Path status;
    private String lastStatus;
    /** Without its spots, the plugin must not save, or they would be lost. */
    private boolean usable;

    @Override
    public void onEnable() {
        saveDefaultConfig();
        try {
            read();
            usable = true;
        } catch (IOException | InvalidConfigurationException | IllegalArgumentException e) {
            getLogger().log(Level.SEVERE, "spots.yml cannot be read, so there are no portals. Correct it or delete it, and restart", e);
            return;
        }
        list = new ServerList(getDataFolder().toPath().resolve("servers.json"));
        status = getDataFolder().toPath().resolve("status.json");
        proxy = new Proxy(this);
        Bukkit.getPluginManager().registerEvents(this, this);
        Bukkit.getScheduler().runTaskTimer(this, this::refresh, 1, 20);
        Bukkit.getScheduler().runTaskTimer(this, () -> Bukkit.getOnlinePlayers().stream().findFirst()
            .ifPresent(p -> proxy.askForPlayers(p, servers.stream().map(Server::name).toList())), 40, 100);
    }

    @Override
    public void onDisable() {
        spots.forEach(Spot::dropLabel);
    }

    // ------------------------------------------------------------- the portals

    private void refresh() {
        try {
            List<Server> now = list.next();
            if (now != null) {
                servers = now;
                assign();
            }
        } catch (IOException e) {
            getLogger().log(Level.WARNING, "The list of servers cannot be read", e);
        }
        draw();
    }

    private void assign() {
        Map<Integer, String> taken = new HashMap<>();
        spots.forEach(s -> taken.put(s.number, s.server));
        Map<Integer, String> next = Places.assign(spots.stream().map(s -> s.number).toList(), taken, servers.stream().map(Server::id).toList());
        spots.forEach(s -> s.server = next.get(s.number));
        if (!next.equals(withoutFree(taken))) {
            save();
        }
    }

    private static Map<Integer, String> withoutFree(Map<Integer, String> taken) {
        Map<Integer, String> out = new HashMap<>(taken);
        out.values().removeIf(v -> v == null);
        return out;
    }

    private Server server(Spot s) {
        return servers.stream().filter(x -> x.id().equals(s.server)).findFirst().orElse(null);
    }

    private void draw() {
        List<Spot> gone = spots.stream().filter(s -> s.loaded() && s.gone()).toList();
        if (!gone.isEmpty()) {
            gone.forEach(s -> {
                getLogger().warning("The frame of spot " + s.number + " is gone, and so is the spot");
                s.dropLabel();
            });
            spots.removeAll(gone);
            assign();
            save();
        }
        for (Spot s : spots) {
            if (!s.loaded()) {
                continue;
            }
            Server to = server(s);
            s.show(to != null && to.open(), to == null ? null : label(to));
        }
        writeStatus();
    }

    private Component label(Server s) {
        Component below = switch (s.state()) {
            case "online" -> {
                Integer n = proxy.players(s.name());
                yield n == null ? null : Component.text(n == 1 ? "1 player" : n + " players", NamedTextColor.GRAY);
            }
            case "starting" -> Component.text("Starting", NamedTextColor.YELLOW);
            default -> Component.text("Offline", NamedTextColor.RED);
        };
        Component name = Component.text(s.name(), NamedTextColor.WHITE, TextDecoration.BOLD);
        // The decoration must not go on to the second line.
        return below == null ? name : Component.text().append(name).append(Component.newline()).append(below).build();
    }

    /** Tells CraftMatrix which server has which spot. */
    private void writeStatus() {
        List<Map<String, Object>> all = new ArrayList<>();
        for (Spot s : spots) {
            Map<String, Object> one = new LinkedHashMap<>();
            one.put("number", s.number);
            one.put("server", s.server);
            all.add(one);
        }
        Map<String, Object> out = new LinkedHashMap<>();
        out.put("proxy_answers", proxy.answers());
        out.put("spots", all);
        String text = new GsonBuilder().serializeNulls().create().toJson(out);
        if (text.equals(lastStatus)) {
            return;
        }
        try {
            Path next = status.resolveSibling("status.json.new");
            Files.writeString(next, text);
            Files.move(next, status, StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        } catch (IOException e) {
            getLogger().log(Level.WARNING, "status.json cannot be written", e);
        }
        lastStatus = text;
    }

    // --------------------------------------------------------------- the spots

    private File file() {
        return new File(getDataFolder(), "spots.yml");
    }

    private void read() throws IOException, InvalidConfigurationException {
        if (!file().exists()) {
            return;
        }
        YamlConfiguration in = new YamlConfiguration();
        in.load(file());
        for (String key : in.getKeys(false)) {
            spots.add(Spot.read(in.getConfigurationSection(key)));
        }
        spots.sort(Comparator.comparingInt(s -> s.number));
    }

    private void save() {
        YamlConfiguration out = new YamlConfiguration();
        for (Spot s : spots) {
            s.write(out.createSection("spot-" + s.number));
        }
        try {
            Path next = file().toPath().resolveSibling("spots.yml.new");
            Files.writeString(next, out.saveToString());
            Files.move(next, file().toPath(), StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
        } catch (IOException e) {
            getLogger().log(Level.SEVERE, "The spots cannot be saved", e);
        }
    }

    // ------------------------------------------------------------- the players

    private Spot spotAt(Block b, boolean openingOnly) {
        for (Spot s : spots) {
            if (openingOnly ? s.inOpening(b) : s.contains(b)) {
                return s;
            }
        }
        return null;
    }

    @EventHandler(priority = EventPriority.HIGH, ignoreCancelled = true)
    public void onMove(PlayerMoveEvent e) {
        Location from = e.getFrom(), to = e.getTo();
        if (from.getBlockX() == to.getBlockX() && from.getBlockY() == to.getBlockY() && from.getBlockZ() == to.getBlockZ()) {
            return;
        }
        Spot spot = spotAt(to.getBlock(), true);
        if (spot == null || spotAt(from.getBlock(), true) == spot) {
            return;
        }
        Server server = server(spot);
        long now = System.currentTimeMillis();
        if (server == null || !server.open()) {
            return;
        }
        // The lobby keeps where players leave it. In the portal, they would
        // come back into it.
        e.setTo(spot.outside(from));
        if (pauses.getOrDefault(e.getPlayer().getUniqueId(), 0L) > now) {
            return;
        }
        pauses.put(e.getPlayer().getUniqueId(), now + PAUSE_MS);
        e.getPlayer().sendActionBar(Component.text("Going to " + server.name(), NamedTextColor.GREEN));
        proxy.send(e.getPlayer(), server.name());
    }

    @EventHandler
    public void onJoin(PlayerJoinEvent e) {
        pauses.put(e.getPlayer().getUniqueId(), System.currentTimeMillis() + PAUSE_MS);
    }

    @EventHandler
    public void onQuit(PlayerQuitEvent e) {
        pauses.remove(e.getPlayer().getUniqueId());
    }

    // The portals must not lead to the Nether, and stay as they are.

    @EventHandler(ignoreCancelled = true)
    public void onPortal(PlayerPortalEvent e) {
        e.setCancelled(near(e.getFrom()));
    }

    @EventHandler(ignoreCancelled = true)
    public void onEntityPortal(EntityPortalEvent e) {
        e.setCancelled(near(e.getFrom()));
    }

    @EventHandler(ignoreCancelled = true)
    public void onSpawn(CreatureSpawnEvent e) {
        if (e.getSpawnReason() == CreatureSpawnEvent.SpawnReason.NETHER_PORTAL && near(e.getLocation())) {
            e.setCancelled(true);
        }
    }

    private boolean near(Location at) {
        return spots.stream().anyMatch(s -> s.distance(at) < Spot.HEIGHT + 1);
    }

    @EventHandler(ignoreCancelled = true)
    public void onPhysics(BlockPhysicsEvent e) {
        if (e.getBlock().getType() == Material.NETHER_PORTAL && spotAt(e.getBlock(), true) != null) {
            e.setCancelled(true);
        }
    }

    @EventHandler(ignoreCancelled = true)
    public void onBreak(BlockBreakEvent e) {
        if (spotAt(e.getBlock(), false) != null) {
            e.setCancelled(true);
            if (e.getPlayer().hasPermission("craftmatrix.lobby")) {
                e.getPlayer().sendMessage(Component.text("This is a spot for a portal. Look at it and use /portals remove", NamedTextColor.RED));
            }
        }
    }

    @EventHandler(ignoreCancelled = true)
    public void onPlace(BlockPlaceEvent e) {
        if (spotAt(e.getBlock(), false) != null) {
            e.setCancelled(true);
        }
    }

    @EventHandler(ignoreCancelled = true)
    public void onExplode(EntityExplodeEvent e) {
        e.blockList().removeIf(b -> spotAt(b, false) != null);
    }

    @EventHandler(ignoreCancelled = true)
    public void onBlockExplode(BlockExplodeEvent e) {
        e.blockList().removeIf(b -> spotAt(b, false) != null);
    }

    // ------------------------------------------------------------- the command

    @Override
    public boolean onCommand(CommandSender sender, Command command, String label, String[] args) {
        if (!usable) {
            return say(sender, NamedTextColor.RED, "spots.yml cannot be read. The log of the server says why");
        }
        String what = args.length == 0 ? "" : args[0].toLowerCase(Locale.ROOT);
        if (what.equals("list")) {
            return showList(sender);
        }
        if (!List.of("add", "remove", "set").contains(what) || what.equals("set") && args.length < 2) {
            return false;
        }
        if (!(sender instanceof Player player)) {
            return say(sender, NamedTextColor.RED, "Only a player can do this, because it needs to know where you look");
        }
        if (what.equals("add")) {
            return add(player);
        }
        Block target = player.getTargetBlockExact(REACH);
        Spot spot = target == null ? null : spotAt(target, false);
        if (spot == null) {
            // Nobody can look at the air in a frame.
            spot = spots.stream().filter(s -> s.distance(player.getLocation()) < 6).min(Comparator.comparingDouble(s -> s.distance(player.getLocation()))).orElse(null);
        }
        if (spot == null) {
            return say(player, NamedTextColor.RED, "Look at a portal or its frame first");
        }
        return what.equals("remove") ? remove(player, spot) : set(player, spot, String.join(" ", List.of(args).subList(1, args.length)));
    }

    private boolean add(Player player) {
        Block floor = player.getTargetBlockExact(REACH);
        if (floor == null) {
            return say(player, NamedTextColor.RED, "Look at the floor where the portal should stand");
        }
        int number = 1;
        while (hasNumber(number)) {
            number++;
        }
        Material frame = Material.matchMaterial(getConfig().getString("frame", ""));
        Spot spot = Spot.at(number, frame == null || !frame.isSolid() ? Material.CRYING_OBSIDIAN : frame, floor, player.getLocation().getDirection());
        if (!spot.fits(spots)) {
            return say(player, NamedTextColor.RED, "There is not enough room here. A portal is " + Spot.WIDTH + " blocks wide and needs " + (Spot.HEIGHT - 1) + " free blocks above the floor");
        }
        spot.build();
        spots.add(spot);
        spots.sort(Comparator.comparingInt(s -> s.number));
        assign();
        save();
        draw();
        Server to = server(spot);
        return say(player, NamedTextColor.GREEN, "Spot " + number + (to == null ? " is free. The next new server gets it" : " leads to " + to.name()));
    }

    private boolean hasNumber(int number) {
        return spots.stream().anyMatch(s -> s.number == number);
    }

    private boolean remove(Player player, Spot spot) {
        spots.remove(spot);
        spot.clear();
        assign();
        save();
        draw();
        return say(player, NamedTextColor.GREEN, "Spot " + spot.number + " is gone, and the blocks from before are back");
    }

    private boolean set(Player player, Spot spot, String name) {
        Server to = servers.stream().filter(s -> s.name().equalsIgnoreCase(name)).findFirst().orElse(null);
        if (to == null) {
            return say(player, NamedTextColor.RED, "There is no server " + name + " here. /portals list shows all of them");
        }
        for (Spot other : spots) {
            if (to.id().equals(other.server)) {
                other.server = spot.server; // they change places
            }
        }
        spot.server = to.id();
        assign();
        save();
        draw();
        return say(player, NamedTextColor.GREEN, "Spot " + spot.number + " leads to " + to.name());
    }

    private boolean showList(CommandSender sender) {
        if (servers.isEmpty()) {
            say(sender, NamedTextColor.GRAY, "CraftMatrix has not sent any servers");
        }
        for (Server s : servers) {
            String at = spots.stream().filter(x -> s.id().equals(x.server)).map(x -> "spot " + x.number).findFirst().orElse("no spot is free");
            say(sender, NamedTextColor.GRAY, s.name() + ": " + at + ", " + s.state());
        }
        long free = spots.stream().filter(s -> s.server == null).count();
        return say(sender, NamedTextColor.GRAY, "Spots: " + spots.size() + ", free: " + free);
    }

    private static boolean say(CommandSender to, NamedTextColor color, String text) {
        to.sendMessage(Component.text(text, color));
        return true;
    }

    @Override
    public List<String> onTabComplete(CommandSender sender, Command command, String label, String[] args) {
        List<String> all = args.length == 1 ? List.of("add", "remove", "list", "set")
            : args.length == 2 && args[0].equalsIgnoreCase("set") ? servers.stream().map(Server::name).toList() : List.of();
        String typed = args[args.length - 1].toLowerCase(Locale.ROOT);
        return all.stream().filter(s -> s.toLowerCase(Locale.ROOT).startsWith(typed)).toList();
    }
}
