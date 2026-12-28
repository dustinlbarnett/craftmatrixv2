package craftmatrix.lobby;

import java.util.ArrayList;
import java.util.List;
import net.kyori.adventure.text.Component;
import org.bukkit.Axis;
import org.bukkit.Bukkit;
import org.bukkit.Location;
import org.bukkit.Material;
import org.bukkit.NamespacedKey;
import org.bukkit.World;
import org.bukkit.block.Block;
import org.bukkit.block.data.BlockData;
import org.bukkit.block.data.Orientable;
import org.bukkit.configuration.ConfigurationSection;
import org.bukkit.entity.Display;
import org.bukkit.entity.TextDisplay;
import org.bukkit.util.Vector;

/**
 * A place for a portal: a frame that is 4 wide and 5 high, around an opening
 * of 2 by 3. The frame always stands. The opening is a portal while its server
 * can be entered, and air otherwise.
 */
final class Spot {
    static final int WIDTH = 4;
    static final int HEIGHT = 5;

    final int number;
    /** Its key, because the id of a world does not outlast every change. */
    final String world;
    final Material frame;
    /** The lowest corner of the frame, which is level with the floor. */
    final int x, y, z;
    /** The direction in which the frame is wide. */
    final Axis axis;
    /** What was there before, by {@link #cell}. */
    private final List<String> before;

    /** The server, or null for a free spot. */
    String server;

    private TextDisplay label;

    Spot(int number, String world, Material frame, int x, int y, int z, Axis axis, List<String> before) {
        this.number = number;
        this.world = world;
        this.frame = frame;
        this.x = x;
        this.y = y;
        this.z = z;
        this.axis = axis;
        this.before = before;
    }

    /** Plans a spot around a block of the floor, across the direction someone looks in. */
    static Spot at(int number, Material frame, Block floor, Vector look) {
        Axis axis = Math.abs(look.getX()) > Math.abs(look.getZ()) ? Axis.Z : Axis.X;
        int x = floor.getX() - (axis == Axis.X ? 1 : 0), z = floor.getZ() - (axis == Axis.Z ? 1 : 0);
        return new Spot(number, floor.getWorld().getKey().toString(), frame, x, floor.getY(), z, axis, new ArrayList<>());
    }

    static Spot read(ConfigurationSection c) {
        Spot s = new Spot(c.getInt("number"), c.getString("world", ""), Material.valueOf(c.getString("frame")), c.getInt("x"), c.getInt("y"), c.getInt("z"),
            Axis.valueOf(c.getString("axis", "X")), c.getStringList("before"));
        s.server = c.getString("server");
        return s;
    }

    void write(ConfigurationSection c) {
        c.set("number", number);
        c.set("world", world);
        c.set("frame", frame.name());
        c.set("x", x);
        c.set("y", y);
        c.set("z", z);
        c.set("axis", axis.name());
        c.set("server", server);
        c.set("before", before);
    }

    private World world() {
        NamespacedKey key = NamespacedKey.fromString(world);
        return key == null ? null : Bukkit.getWorld(key);
    }

    private static boolean opening(int along, int up) {
        return along > 0 && along < WIDTH - 1 && up > 0 && up < HEIGHT - 1;
    }

    private Block cell(World w, int along, int up) {
        return axis == Axis.X ? w.getBlockAt(x + along, y + up, z) : w.getBlockAt(x, y + up, z + along);
    }

    boolean contains(Block b) {
        return holds(b, false);
    }

    boolean inOpening(Block b) {
        return holds(b, true);
    }

    private boolean holds(Block b, boolean openingOnly) {
        int along = axis == Axis.X ? b.getX() - x : b.getZ() - z, across = axis == Axis.X ? b.getZ() - z : b.getX() - x, up = b.getY() - y;
        return across == 0 && along >= 0 && along < WIDTH && up >= 0 && up < HEIGHT && b.getWorld().getKey().toString().equals(world)
            && (!openingOnly || opening(along, up));
    }

    /** Whether nothing is in the way. The lowest row may replace the floor. */
    boolean fits(List<Spot> others) {
        World w = world();
        if (w == null || y < w.getMinHeight() || y + HEIGHT > w.getMaxHeight()) {
            return false;
        }
        for (int along = 0; along < WIDTH; along++) {
            for (int up = 0; up < HEIGHT; up++) {
                Block b = cell(w, along, up);
                if (up > 0 && !b.getType().isAir() || b.getState() instanceof org.bukkit.block.TileState || others.stream().anyMatch(o -> o.contains(b))) {
                    return false;
                }
            }
        }
        return true;
    }

    void build() {
        World w = world();
        for (int along = 0; along < WIDTH; along++) {
            for (int up = 0; up < HEIGHT; up++) {
                Block b = cell(w, along, up);
                before.add(b.getBlockData().getAsString());
                if (!opening(along, up)) {
                    b.setType(frame, false);
                }
            }
        }
    }

    /** Puts everything back as it was. */
    void clear() {
        dropLabel();
        World w = world();
        if (w == null) {
            return;
        }
        for (int along = 0; along < WIDTH; along++) {
            for (int up = 0; up < HEIGHT; up++) {
                int at = along * HEIGHT + up;
                cell(w, along, up).setBlockData(at < before.size() ? Bukkit.createBlockData(before.get(at)) : Material.AIR.createBlockData(), false);
            }
        }
    }

    /** Whether the blocks can be changed without loading their part of the world. */
    boolean loaded() {
        World w = world();
        return w != null && w.isChunkLoaded(x >> 4, z >> 4) && w.isChunkLoaded(cell(w, WIDTH - 1, 0).getX() >> 4, cell(w, WIDTH - 1, 0).getZ() >> 4);
    }

    /** Whether the frame is no longer there, such as after the world was replaced. The spot must be loaded. */
    boolean gone() {
        World w = world();
        return cell(w, 0, 0).getType() != frame && cell(w, WIDTH - 1, 0).getType() != frame
            && cell(w, 0, HEIGHT - 1).getType() != frame && cell(w, WIDTH - 1, HEIGHT - 1).getType() != frame;
    }

    /** Shows the portal or air, and the text above it. Without a text there is none. The spot must be loaded. */
    void show(boolean open, Component text) {
        World w = world();
        BlockData wanted = (open ? Material.NETHER_PORTAL : Material.AIR).createBlockData();
        if (wanted instanceof Orientable o) {
            o.setAxis(axis);
        }
        for (int along = 1; along < WIDTH - 1; along++) {
            for (int up = 1; up < HEIGHT - 1; up++) {
                Block b = cell(w, along, up);
                if (!b.getBlockData().equals(wanted)) {
                    b.setBlockData(wanted, false); // without a real frame, the game would remove it
                }
            }
        }
        if (text == null) {
            dropLabel();
            return;
        }
        if (label == null || !label.isValid()) {
            label = w.spawn(middle(0).add(0, HEIGHT + 0.2, 0), TextDisplay.class, d -> {
                d.setPersistent(false); // it is made again after a restart
                d.setBillboard(Display.Billboard.CENTER);
                d.setSeeThrough(false);
            });
        }
        if (!text.equals(label.text())) {
            label.text(text);
        }
    }

    void dropLabel() {
        if (label != null) {
            label.remove();
            label = null;
        }
    }

    /** The middle of the frame at the floor, or a point that many blocks in front of it or, if negative, behind it. */
    private Location middle(double front) {
        double wide = WIDTH / 2.0;
        return axis == Axis.X ? new Location(world(), x + wide, y, z + 0.5 + front) : new Location(world(), x + 0.5 + front, y, z + wide);
    }

    /** Where someone stands who came from there and is sent back out. */
    Location outside(Location from) {
        double side = axis == Axis.X ? from.getZ() - (z + 0.5) : from.getX() - (x + 0.5);
        Location to = middle(side < 0 ? -1.5 : 1.5);
        to.setY(Math.max(from.getY(), y + 1));
        to.setYaw(from.getYaw());
        to.setPitch(from.getPitch());
        return to;
    }

    double distance(Location from) {
        return from.getWorld().getKey().toString().equals(world) ? middle(0).distance(from) : Double.MAX_VALUE;
    }
}
