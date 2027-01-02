package craftmatrix.protect;

import java.util.Set;

/**
 * What everyone may use in a protected world, by the names of Minecraft. What is
 * not listed is refused, so that blocks and items of a newer version are too.
 */
final class Rules {
    private Rules() {}

    /** These only open a menu that belongs to the player. */
    private static final Set<String> MENUS = Set.of("CRAFTING_TABLE", "ENDER_CHEST", "STONECUTTER", "GRINDSTONE", "LOOM", "SMITHING_TABLE", "CARTOGRAPHY_TABLE", "ENCHANTING_TABLE", "BELL");

    /** Items that change nothing in the world. Food and armor are, too. */
    private static final Set<String> ITEMS = Set.of("BOW", "CROSSBOW", "TRIDENT", "SHIELD", "ENDER_PEARL", "SNOWBALL", "FISHING_ROD", "GOAT_HORN", "SPYGLASS", "WRITTEN_BOOK",
        "WRITABLE_BOOK", "COMPASS", "RECOVERY_COMPASS", "CLOCK", "MAP", "FILLED_MAP", "FIREWORK_ROCKET", "POTION", "MILK_BUCKET", "OMINOUS_BOTTLE", "BUNDLE");

    /**
     * Whether everyone may use a block with a right click.
     *
     * @param item what the player holds, or null for an empty hand
     * @param harmless whether everyone may use that item
     */
    static boolean block(String block, String item, boolean harmless) {
        if (block.endsWith("_SIGN")) {
            return item == null || harmless; // not with dye or wax
        }
        if (block.equals("LECTERN")) {
            return item == null; // a book would stay on it
        }
        // Trapdoors and levers are not here, because they stay as someone leaves them.
        return block.endsWith("_DOOR") || block.endsWith("_FENCE_GATE") || block.endsWith("_BUTTON") || MENUS.contains(block);
    }

    /** Whether everyone may use an item that is neither food nor armor. */
    static boolean item(String item) {
        return ITEMS.contains(item) || item.endsWith("_BUNDLE");
    }

    /** Whether a block may react to someone who steps on it. Farmland and turtle eggs would break. */
    static boolean step(String block) {
        return block.endsWith("_PRESSURE_PLATE") || block.equals("TRIPWIRE") || block.equals("BIG_DRIPLEAF");
    }
}
