# Protect this server (M9)

A small plugin for Paper servers, mostly for lobbies. Only operators can change the worlds of the server. An Admin turns it on under **Settings**, with `updateProtection`.

`craftmatrix-protect.jar` is in the repository, like [the plugin for portals](../lobby/README.md), and is built with the same script. After a change in `src/`, run `./build.sh`. Raise `VERSION` with each change that goes to users, so that the console offers the update.

It has no settings. Who has the permission `craftmatrix.build` can change everything. Operators have it, and a plugin for permissions can give it to others. It works in every dimension, and also if there are no operators.

| For everyone else | |
| --- | --- |
| Refused | Breaking and placing blocks, buckets, fire, chests and other containers, trapdoors, levers, beds, pots, item frames, armor stands, animals, and every block or item that `Rules.java` does not list |
| Still possible | Doors, gates, buttons, pressure plates, signs that do something on a click, lecterns, crafting tables and similar menus, ender chests, minecarts, food, bows, ender pearls, and fights with monsters and players |

Explosions leave all blocks. Fire does not spread or burn anything, and mobs change nothing. Plants still grow, water still flows, and redstone, pistons and dispensers work, because operators built those.

The portals of a lobby keep working. That plugin sets its blocks itself, which is no event of a player.
