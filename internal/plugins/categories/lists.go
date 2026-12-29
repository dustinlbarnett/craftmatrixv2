package categories

var kinds = map[string]*kind{
	"plugin": {class: Class{Slug: "bukkit-plugins"}, list: `
		Admin tools                    | admin_tools      | management     | admin-tools
		Adventure                      |                  | adventure      |
		Chat and social                | chat             | social         | chat-related
		Cursed                         |                  | cursed         |
		Decoration                     |                  | decoration     |
		Economy                        | economy          | economy        | economy
		Equipment                      |                  | equipment      |
		Fixes                          |                  |                | fixes
		Food                           |                  | food           |
		Fun                            |                  |                | fun
		Gameplay                       | gameplay         | game-mechanics | mechanics
		General                        |                  |                | general
		Information                    |                  |                | informational
		Libraries and developer tools  | dev_tools        | library        | developer-tools
		Magic                          |                  | magic          |
		Minigames                      | games            | minigame       |
		Miscellaneous                  | misc             |                | miscellaneous
		Mobs                           |                  | mobs           |
		Performance                    |                  | optimization   |
		Protection                     | protection       |                | anti-griefing-tools
		Role playing                   | role_playing     |                | role-playing
		Storage                        |                  | storage        |
		Technology                     |                  | technology     |
		Teleportation                  |                  |                | teleportation
		Transportation                 |                  | transportation |
		Twitch                         |                  |                | twitch-integration
		Utility                        |                  | utility        |
		Website administration         |                  |                | website-administration
		World generation               |                  | worldgen       | world-generators
		World management               | world_management |                | world-editing-and-management
	`},
	"mod": {class: Class{Slug: "mc-mods"}, list: `
		Adventure and RPG              | | adventure      | adventure-rpg
		Armor, tools and weapons       | | equipment      | armor-weapons-tools
		Bug fixes                      | |                | bug-fixes
		Cosmetic                       | |                | cosmetic
		Creative mode                  | |                | creativemode
		Cursed                         | | cursed         |
		Decoration                     | | decoration     |
		Economy                        | | economy        |
		Education                      | |                | education
		Food                           | | food           | mc-food
		Game mechanics                 | | game-mechanics |
		Horror                         | |                | horror
		Libraries                      | | library        | library-api
		Magic                          | | magic          | magic
		Map and information            | |                | map-information
		MCreator                       | |                | mc-creator
		Minigames                      | | minigame       |
		Miscellaneous                  | |                | mc-miscellaneous
		Mobs                           | | mobs           | world-mobs
		ModJam 2025                    | |                | modjam-2025
		Performance                    | | optimization   | performance
		Redstone                       | |                | redstone
		Server management              | | management     | server-utility
		Social                         | | social         |
		Storage                        | | storage        | storage
		Technology                     | | technology     | technology
		Transportation                 | | transportation | technology-player-transport
		Twitch                         | |                | twitch-integration
		Utility                        | | utility        | utility-qol
		World generation               | | worldgen       | world-gen
		Technology
		Automation                     | |                | technology-automation
		Energy                         | |                | technology-energy
		Energy, fluid and item transport | |              | technology-item-fluid-energy-transport
		Farming                        | |                | technology-farming
		Genetics                       | |                | technology-genetics
		Processing                     | |                | technology-processing
		World generation
		Biomes                         | |                | world-biomes
		Dimensions                     | |                | world-dimensions
		Ores and resources             | |                | world-ores-resources
		Structures                     | |                | world-structures
		Made for another mod
		Any other mod                  | |                | mc-addons
		Applied Energistics 2          | |                | applied-energistics-2
		Blood Magic                    | |                | blood-magic
		BuildCraft                     | |                | addons-buildcraft
		CraftTweaker                   | |                | crafttweaker
		Create                         | |                | create
		Farmer's Delight               | |                | farmers-delight
		Forestry                       | |                | addons-forestry
		Galacticraft                   | |                | galacticraft
		IndustrialCraft                | |                | addons-industrialcraft
		Integrated Dynamics            | |                | integrated-dynamics
		KubeJS                         | |                | kubejs
		Refined Storage                | |                | refined-storage
		Skyblock                       | |                | skyblock
		Thaumcraft                     | |                | addons-thaumcraft
		Thermal Expansion              | |                | addons-thermalexpansion
		Tinkers' Construct             | |                | addons-tinkers-construct
		Twilight Forest                | |                | twilight-forest
	`},
	"modpack": {class: Class{Slug: "modpacks"}, list: `
		Adventure and RPG              | | adventure      | adventure-and-rpg
		Challenging                    | | challenging    |
		Combat and PvP                 | | combat         | combat-pvp
		Expert                         | |                | expert
		Exploration                    | |                | exploration
		Extra large                    | |                | extra-large
		FTB official packs             | |                | ftb-official-pack
		Hardcore                       | |                | hardcore
		Horror                         | |                | horror
		Kitchen sink                   | | kitchen-sink   |
		Lightweight                    | | lightweight    | small-light
		Magic                          | | magic          | magic
		Map based                      | |                | map-based
		Minigames                      | |                | mini-game
		Multiplayer                    | | multiplayer    | multiplayer
		Performance                    | | optimization   |
		Quests                         | | quests         | quests
		RLCraft                        | |                | rlcraft
		Sci-fi                         | |                | sci-fi
		Skyblock                       | |                | skyblock
		Technology                     | | technology     | tech
		Vanilla+                       | |                | vanilla
	`},
	"server": {list: `
		Gameplay
		Anarchy                        | | anarchy          |
		Battle royale                  | | battle-royale    |
		Bed Wars                       | | bedwars          |
		Factions                       | | factions         |
		Gens                           | | gens             |
		KitPvP                         | | kitpvp           |
		Lifesteal                      | | lifesteal        |
		Microgames                     | | microgames       |
		Minigames                      | | minigames        |
		OneBlock                       | | oneblock         |
		Parkour                        | | parkour          |
		Prison                         | | prison           |
		Racing                         | | racing           |
		RPG                            | | rpg              |
		Skyblock                       | | skyblock         |
		Towns                          | | towns            |
		Vanilla-like                   | | vanilla-like     |
		Features
		Bosses                         | | bosses           |
		Classes                        | | classes          |
		Custom content                 | | custom-content   |
		Dungeons                       | | dungeons         |
		Economy                        | | economy          |
		Media                          | | media            |
		OP                             | | op               |
		Personal worlds                | | personal-worlds  |
		Plots                          | | plots            |
		Pokémon                        | | pokemon          |
		PvE                            | | pve              |
		PvP                            | | pvp              |
		Quests                         | | questing         |
		Teams                          | | teams            |
		Community
		Competitive                    | | competitive      |
		Creator community              | | creator-community |
		MMO                            | | mmo              |
		Recording SMP                  | | recording-smp    |
		Role playing                   | | roleplay         |
		SMP                            | | smp              |
		Social                         | | social           |
		Technical                      | | technical        |
		Rules
		Adventure mode                 | | adventure-mode   |
		Creative mode                  | | creative-mode    |
		Crossplay                      | | crossplay        |
		Hardcore mode                  | | hardcore-mode    |
		Keep inventory                 | | keep-inventory   |
		Network                        | | network          |
		Offline mode                   | | offline-mode     |
		Survival mode                  | | survival-mode    |
		Whitelisted                    | | whitelisted      |
		World resets                   | | world-resets     |
	`},
	"data_pack": {class: Class{Slug: "data-packs"}, list: `
		Adventure                      | | adventure      | adventure
		Cursed                         | | cursed         |
		Decoration                     | | decoration     |
		Economy                        | | economy        |
		Equipment                      | | equipment      |
		Fantasy                        | |                | fantasy
		Food                           | | food           |
		Game mechanics                 | | game-mechanics |
		Libraries                      | | library        | library
		Magic                          | | magic          | magic
		Management                     | | management     |
		Minigames                      | | minigame       |
		Miscellaneous                  | |                | miscellaneous
		Mobs                           | | mobs           |
		Mod support                    | |                | mod-support
		ModJam 2025                    | |                | modjam-2025
		Performance                    | | optimization   |
		Social                         | | social         |
		Storage                        | | storage        |
		Technology                     | | technology     | tech
		Transportation                 | | transportation |
		Utility                        | | utility        | utility
		World generation               | | worldgen       |
	`},
	"resource_pack": {class: Class{Slug: "texture-packs"}, list: `
		Animated                       | |                | animated
		Combat                         | | combat         |
		Cursed                         | | cursed         |
		Data packs                     | |                | data-packs
		Decoration                     | | decoration     |
		Medieval                       | |                | medieval
		Miscellaneous                  | |                | miscellaneous
		Mod support                    | | modded         | mod-support
		Modern                         | |                | modern
		ModJam 2025                    | |                | modjam-2025
		Realistic                      | | realistic      | photo-realistic
		Simplistic                     | | simplistic     |
		Steampunk                      | |                | steampunk
		Themed                         | | themed         |
		Traditional                    | |                | traditional
		Tweaks                         | | tweaks         |
		Utility                        | | utility        |
		Vanilla-like                   | | vanilla-like   |
		Resolution
		8x or lower                    | | 8x-            |
		16x                            | | 16x            | sixteen-x
		32x                            | | 32x            | thirty-two-x
		48x                            | | 48x            |
		64x                            | | 64x            | sixty-four-x
		128x                           | | 128x           | one-twenty-eight-x
		256x                           | | 256x           | two-fifty-six-x
		512x or higher                 | | 512x+          | five-twelve-x-and-beyond
		What it changes
		Audio                          | | audio          |
		Blocks                         | | blocks         |
		Core shaders                   | | core-shaders   |
		Entities                       | | entities       |
		Environment                    | | environment    |
		Equipment                      | | equipment      |
		Fonts                          | | fonts          | font-packs
		GUI                            | | gui            |
		Items                          | | items          |
		Languages                      | | locale         |
		Models                         | | models         |
	`},
	"shader": {class: Class{Slug: "shaders"}, list: `
		Cartoon                        | | cartoon          |
		Cursed                         | | cursed           |
		Fantasy                        | | fantasy          | fantasy
		Realistic                      | | realistic        | realistic
		Semi-realistic                 | | semi-realistic   |
		Vanilla-like                   | | vanilla-like     | vanilla
		Features
		Atmosphere                     | | atmosphere       |
		Bloom                          | | bloom            |
		Colored lighting               | | colored-lighting |
		Foliage                        | | foliage          |
		Path tracing                   | | path-tracing     |
		PBR                            | | pbr              |
		Reflections                    | | reflections      |
		Shadows                        | | shadows          |
		What it asks of a computer
		Very little                    | | potato           |
		Little                         | | low              |
		Medium                         | | medium           |
		Much                           | | high             |
		Only for screenshots           | | screenshot       |
	`},
	"customization": {class: Class{Slug: "customization"}, list: `
		Configuration                  | | | configuration
		FancyMenu                      | | | fancymenu
		Guidebook                      | | | guidebook
		Lucky blocks                   | | | lucky-blocks
		Quests                         | | | quests
		Scripts                        | | | scripts
		Quests
		Hardcore Questing Mode         | | | hardcore-questing-mode
		Progression                    | | | progression
		Scripts
		Building Gadgets               | | | building-gadgets
		CraftTweaker                   | | | crafttweaker
		Recipes                        | | | recipes
		World generation               | | | world-gen
	`},
	"mod_addon": {class: Class{Slug: "mc-addons"}, list: `
		Resource packs                 | | | resource-packs
		Scenarios                      | | | scenarios
		Worlds                         | | | worlds
	`},
	"world": {class: Class{Slug: "worlds"}, list: `
		Adventure                      | | | adventure
		Creation                       | | | creation
		Game map                       | | | game-map
		Modded world                   | | | modded-world
		Parkour                        | | | parkour
		Puzzle                         | | | puzzle
		Survival                       | | | survival
	`},
	"addon": {class: Class{true, "addons"}, list: `
		Armor, tools and weapons       | | | armor-tools-and-weapons
		Cosmetics                      | | | cosmetics
		Data packs                     | | | data-packs
		Fantasy                        | | | fantasy
		Food                           | | | food
		Horror                         | | | horror
		Magic                          | | | magic
		Maps                           | | | maps
		Minecraft Addon Maker          | | | minecraft-addon-maker
		ModJam 2025                    | | | modjam-2025
		Multiplayer                    | | | multiplayer
		Performance                    | | | performance
		Role playing                   | | | roleplay
		Skins                          | | | skins
		Survival                       | | | survival
		Technology                     | | | technology
		Texture packs                  | | | texture-packs
		Utility                        | | | utility
		Vanilla+                       | | | vanilla
		Skins
		Mobs                           | | | mobs
		Players                        | | | players
		Texture packs
		Miscellaneous                  | | | miscellaneous
		PvP                            | | | pvp
		Realistic                      | | | realistic
		Simplistic                     | | | simplistic
		Themed                         | | | themed
	`},
	"bedrock_world": {class: Class{true, "maps"}, list: `
		Adventure                      | | | adventure
		Complete the monument          | | | ctm
		Creation                       | | | creation
		Custom terrain                 | | | custom-terrain
		Minigames                      | | | minigame
		Parkour                        | | | parkour
		Puzzle                         | | | puzzle
		PvP                            | | | pvp
		Redstone                       | | | redstone
		Roller coasters                | | | rollercoaster
		Survival                       | | | survival
	`},
	"bedrock_resource_pack": {class: Class{true, "texture-packs"}, list: `
		3D packs                       | | | l-3d-packs
		Enhanced visuals               | | | enhanced-visuals
		GUI                            | | | gui
		Miscellaneous                  | | | miscellaneous
		ModJam 2025                    | | | modjam-2025
		Performance                    | | | performance
		PvP                            | | | pvp
		Realistic                      | | | realistic
		Shaders                        | | | shaders
		Simplistic                     | | | simplistic
		Themed                         | | | themed
		Utility                        | | | utility
		Resolution
		16x                            | | | x16
		32x                            | | | x32
		64x                            | | | x64
		128x                           | | | x128
	`},
	"bedrock_script": {class: Class{true, "scripts"}, list: `
		Scripts                        | | | scripts
		Utility                        | | | utility
	`},
	"bedrock_skin": {class: Class{true, "skins"}, list: `
		Mobs                           | | | mobs
		Players                        | | | players
		Skin packs                     | | | skin-packs
	`},
}
