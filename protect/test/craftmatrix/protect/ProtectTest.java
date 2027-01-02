package craftmatrix.protect;

/** Needs no server and no framework. Run with -ea. */
public final class ProtectTest {
    public static void main(String[] args) {
        for (String b : new String[] {"OAK_DOOR", "CHERRY_FENCE_GATE", "STONE_BUTTON", "CRAFTING_TABLE", "ENDER_CHEST", "OAK_WALL_SIGN", "LECTERN"}) {
            assert Rules.block(b, null, false) : b;
        }
        for (String b : new String[] {"OAK_TRAPDOOR", "LEVER", "CHEST", "BARREL", "SHULKER_BOX", "FLOWER_POT", "RED_BED", "ANVIL", "REPEATER", "CAKE", "SOMETHING_NEW"}) {
            assert !Rules.block(b, null, false) : b;
        }
        assert Rules.block("OAK_SIGN", "COMPASS", true);
        assert !Rules.block("OAK_SIGN", "RED_DYE", false);
        assert !Rules.block("LECTERN", "WRITTEN_BOOK", true);
        assert Rules.block("OAK_DOOR", "STONE", false);

        for (String i : new String[] {"BOW", "COMPASS", "ENDER_PEARL", "BUNDLE", "RED_BUNDLE"}) {
            assert Rules.item(i) : i;
        }
        for (String i : new String[] {"FLINT_AND_STEEL", "WATER_BUCKET", "BONE_MEAL", "PIG_SPAWN_EGG", "OAK_BOAT", "ARMOR_STAND", "DIAMOND_HOE", "EGG", "WIND_CHARGE", "TNT"}) {
            assert !Rules.item(i) : i;
        }
        assert Rules.step("OAK_PRESSURE_PLATE") && Rules.step("TRIPWIRE");
        assert !Rules.step("FARMLAND") && !Rules.step("TURTLE_EGG");
        System.out.println("The rules are right");
    }
}
