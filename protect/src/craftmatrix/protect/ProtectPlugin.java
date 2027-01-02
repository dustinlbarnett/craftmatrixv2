package craftmatrix.protect;

import net.kyori.adventure.text.Component;
import net.kyori.adventure.text.format.NamedTextColor;
import org.bukkit.Bukkit;
import org.bukkit.GameMode;
import org.bukkit.Material;
import org.bukkit.Tag;
import org.bukkit.block.Block;
import org.bukkit.entity.ArmorStand;
import org.bukkit.entity.EnderCrystal;
import org.bukkit.entity.Enemy;
import org.bukkit.entity.Entity;
import org.bukkit.entity.EntityType;
import org.bukkit.entity.FallingBlock;
import org.bukkit.entity.Hanging;
import org.bukkit.entity.Player;
import org.bukkit.entity.Projectile;
import org.bukkit.entity.TNTPrimed;
import org.bukkit.event.Cancellable;
import org.bukkit.event.Event;
import org.bukkit.event.EventHandler;
import org.bukkit.event.EventPriority;
import org.bukkit.event.Listener;
import org.bukkit.event.block.Action;
import org.bukkit.event.block.BlockBreakEvent;
import org.bukkit.event.block.BlockBurnEvent;
import org.bukkit.event.block.BlockExplodeEvent;
import org.bukkit.event.block.BlockFertilizeEvent;
import org.bukkit.event.block.BlockIgniteEvent;
import org.bukkit.event.block.BlockPlaceEvent;
import org.bukkit.event.block.CauldronLevelChangeEvent;
import org.bukkit.event.block.EntityBlockFormEvent;
import org.bukkit.event.block.SignChangeEvent;
import org.bukkit.event.block.TNTPrimeEvent;
import org.bukkit.event.entity.EntityChangeBlockEvent;
import org.bukkit.event.entity.EntityDamageByBlockEvent;
import org.bukkit.event.entity.EntityDamageByEntityEvent;
import org.bukkit.event.entity.EntityExplodeEvent;
import org.bukkit.event.entity.EntityInteractEvent;
import org.bukkit.event.entity.EntityPlaceEvent;
import org.bukkit.event.entity.PlayerLeashEntityEvent;
import org.bukkit.event.hanging.HangingBreakByEntityEvent;
import org.bukkit.event.hanging.HangingBreakEvent;
import org.bukkit.event.hanging.HangingPlaceEvent;
import org.bukkit.event.player.PlayerArmorStandManipulateEvent;
import org.bukkit.event.player.PlayerBucketEmptyEvent;
import org.bukkit.event.player.PlayerBucketFillEvent;
import org.bukkit.event.player.PlayerFishEvent;
import org.bukkit.event.player.PlayerHarvestBlockEvent;
import org.bukkit.event.player.PlayerInteractAtEntityEvent;
import org.bukkit.event.player.PlayerInteractEntityEvent;
import org.bukkit.event.player.PlayerInteractEvent;
import org.bukkit.event.player.PlayerTakeLecternBookEvent;
import org.bukkit.event.player.PlayerUnleashEntityEvent;
import org.bukkit.event.vehicle.VehicleDamageEvent;
import org.bukkit.event.vehicle.VehicleDestroyEvent;
import org.bukkit.event.world.PortalCreateEvent;
import org.bukkit.inventory.EquipmentSlot;
import org.bukkit.inventory.ItemStack;
import org.bukkit.plugin.java.JavaPlugin;

/**
 * Lets only operators change any world of this server. Nothing else may change
 * them either, such as explosions, fire and mobs.
 *
 * Every rule comes late, so that plugins for menus and warps still see the clicks.
 */
public final class ProtectPlugin extends JavaPlugin implements Listener {
    private static final String PERMISSION = "craftmatrix.build";

    @Override
    public void onEnable() {
        Bukkit.getPluginManager().registerEvents(this, this);
    }

    private static boolean may(Entity who) {
        return who != null && who.hasPermission(PERMISSION);
    }

    /** Who is behind what an entity does, such as the archer behind an arrow. */
    private static Entity behind(Entity e) {
        if (e instanceof Projectile p) {
            return p.getShooter() instanceof Entity shooter ? shooter : null;
        }
        return e instanceof TNTPrimed tnt ? tnt.getSource() : e;
    }

    private static void tell(Player p) {
        p.sendActionBar(Component.text("Only operators can change this server", NamedTextColor.RED));
    }

    private static void only(Player p, Cancellable e) {
        if (!may(p)) {
            e.setCancelled(true);
            tell(p);
        }
    }

    // --------------------------------------------------------- clicks and steps

    /** A click into the air counts as cancelled from the start, so those come here too. */
    @EventHandler(priority = EventPriority.HIGHEST)
    public void onInteract(PlayerInteractEvent e) {
        Player p = e.getPlayer();
        if (may(p)) {
            return;
        }
        Block b = e.getClickedBlock();
        switch (e.getAction()) {
            case PHYSICAL -> {
                if (b != null && !Rules.step(b.getType().name())) {
                    e.setCancelled(true);
                }
            }
            case LEFT_CLICK_BLOCK -> {
                if (e.useInteractedBlock() != Event.Result.DENY && p.getGameMode() != GameMode.ADVENTURE) {
                    tell(p);
                }
                e.setCancelled(true); // some blocks react to it, such as a dragon egg
            }
            case RIGHT_CLICK_BLOCK, RIGHT_CLICK_AIR -> rightClick(e, p, b);
            default -> { }
        }
    }

    private static void rightClick(PlayerInteractEvent e, Player p, Block b) {
        ItemStack held = e.getItem();
        Material item = held == null || held.getType().isAir() ? null : held.getType();
        boolean harmless = item != null && harmless(item, b), tell = false;
        if (item != null && !harmless && e.useItemInHand() != Event.Result.DENY) {
            e.setUseItemInHand(Event.Result.DENY);
            tell = e.getAction() == Action.RIGHT_CLICK_BLOCK && item.isBlock();
            p.updateInventory(); // the game of the player has already taken one away
        }
        if (b != null && e.useInteractedBlock() != Event.Result.DENY && !Rules.block(b.getType().name(), item == null ? null : item.name(), harmless)) {
            // A block that nobody can use is left alone, or plugins that come even later would take every click for a refused one.
            boolean usable = b.getType().isInteractable();
            if (usable || item != null && !harmless) {
                e.setUseInteractedBlock(Event.Result.DENY);
                tell |= usable;
            }
        }
        if (tell) {
            tell(p);
        }
    }

    private static boolean harmless(Material item, Block on) {
        if (item == Material.POTION) {
            return on == null || !Tag.CONVERTABLE_TO_MUD.isTagged(on.getType());
        }
        // What is food or armor and can also be placed is refused there.
        return Rules.item(item.name()) || item.isEdible() || item.getEquipmentSlot() != EquipmentSlot.HAND;
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onStep(EntityInteractEvent e) {
        if (!Rules.step(e.getBlock().getType().name()) && !e.getBlock().getType().name().endsWith("_BUTTON")) {
            e.setCancelled(true);
        }
    }

    // --------------------------------------------------------------- the blocks

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onBreak(BlockBreakEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onPlace(BlockPlaceEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onEmpty(PlayerBucketEmptyEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onFill(PlayerBucketFillEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onSign(SignChangeEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onHarvest(PlayerHarvestBlockEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onTakeBook(PlayerTakeLecternBookEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onFertilize(BlockFertilizeEvent e) {
        if (e.getPlayer() != null) { // otherwise it is a dispenser
            only(e.getPlayer(), e);
        }
    }

    /** Mobs, and arrows that break or light something. Sand may still fall. */
    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onChange(EntityChangeBlockEvent e) {
        if (!(e.getEntity() instanceof FallingBlock) && !may(behind(e.getEntity()))) {
            e.setCancelled(true);
        }
    }

    /** Ice under boots with Frost Walker, and the trail of a snow golem. */
    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onForm(EntityBlockFormEvent e) {
        if (!may(e.getEntity())) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onCauldron(CauldronLevelChangeEvent e) {
        if (e.getEntity() != null && !may(behind(e.getEntity()))) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onIgnite(BlockIgniteEvent e) {
        if (!may(behind(e.getIgnitingEntity()))) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onBurn(BlockBurnEvent e) {
        e.setCancelled(true);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onPrime(TNTPrimeEvent e) {
        if (e.getPrimingEntity() != null && !may(behind(e.getPrimingEntity()))) {
            e.setCancelled(true);
        }
    }

    /** Explosions still hurt and can be seen, but leave every block. */
    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onExplode(EntityExplodeEvent e) {
        e.blockList().clear();
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onBlockExplode(BlockExplodeEvent e) {
        e.blockList().clear();
    }

    /** Going through a portal to the Nether builds one on the other side. */
    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onPortal(PortalCreateEvent e) {
        if (e.getReason() == PortalCreateEvent.CreateReason.NETHER_PAIR && !may(e.getEntity())) {
            e.setCancelled(true);
        }
    }

    // ------------------------------------------------- what stands in the world

    private static void use(PlayerInteractEntityEvent e) {
        EntityType type = e.getRightClicked().getType();
        if (type != EntityType.PLAYER && type != EntityType.MINECART && !may(e.getPlayer())) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onUse(PlayerInteractEntityEvent e) {
        use(e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onUseAt(PlayerInteractAtEntityEvent e) {
        use(e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onArmorStand(PlayerArmorStandManipulateEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onLeash(PlayerLeashEntityEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onUnleash(PlayerUnleashEntityEvent e) {
        only(e.getPlayer(), e);
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onPlaceEntity(EntityPlaceEvent e) {
        if (e.getPlayer() != null) {
            only(e.getPlayer(), e);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onHang(HangingPlaceEvent e) {
        if (e.getPlayer() != null) {
            only(e.getPlayer(), e);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onUnhang(HangingBreakEvent e) {
        boolean refused = e instanceof HangingBreakByEntityEvent by ? !may(behind(by.getRemover())) : e.getCause() == HangingBreakEvent.RemoveCause.EXPLOSION;
        if (refused) {
            e.setCancelled(true);
        }
    }

    private static boolean furniture(Entity e) {
        return e instanceof ArmorStand || e instanceof Hanging || e instanceof EnderCrystal;
    }

    /** Players can defend themselves against monsters, but leave animals alone. Fights between players are a setting of the server. */
    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onHurt(EntityDamageByEntityEvent e) {
        Entity by = behind(e.getDamager()), hurt = e.getEntity();
        if (may(by) || hurt instanceof Player || hurt instanceof Enemy) {
            return;
        }
        if (by instanceof Player || furniture(hurt)) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onBlast(EntityDamageByBlockEvent e) {
        if (furniture(e.getEntity()) && e.getCause() == EntityDamageByBlockEvent.DamageCause.BLOCK_EXPLOSION) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onVehicle(VehicleDamageEvent e) {
        if (!may(behind(e.getAttacker()))) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onVehicleGone(VehicleDestroyEvent e) {
        if (!may(behind(e.getAttacker()))) {
            e.setCancelled(true);
        }
    }

    @EventHandler(priority = EventPriority.HIGHEST, ignoreCancelled = true)
    public void onFish(PlayerFishEvent e) {
        if (e.getState() == PlayerFishEvent.State.CAUGHT_ENTITY && !(e.getCaught() instanceof Player) && !may(e.getPlayer())) {
            e.setCancelled(true);
        }
    }
}
