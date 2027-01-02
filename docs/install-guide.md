# Install guide

This guide sets up CraftMatrix from nothing. You install the **control plane** once, on one Linux machine. It holds the web console. Then you add each **game host**, which is a Linux machine that runs Minecraft servers.

- [What you need](#what-you-need)
- [Install the control plane](#install-the-control-plane)
- [Add a game host](#add-a-game-host)
- [Your first server](#your-first-server)
- [Back up your servers](#back-up-your-servers)
- [Back up and restore the control plane](#back-up-and-restore-the-control-plane)
- [Update](#update)
- [Change, move or remove](#change-move-or-remove)
- [Problems and fixes](#problems-and-fixes)
- [What the installers change](#what-the-installers-change)

## What you need

| | Control plane | Game host |
| --- | --- | --- |
| Linux | Any that runs Docker Engine | Ubuntu LTS from 22.04, Debian from 12, or Rocky Linux from 9 |
| Processor | x86-64 or ARM64 | x86-64 or ARM64 |
| Memory | 400 MB that are free, or 2 GB to build it yourself | 2 GB, plus the memory of your servers. The Paper template uses 4 GB |
| Free disk | 2 GB, or 5 GB to build it yourself | 10 GB for each server is a good start |
| Access | root or `sudo` | root or `sudo` |
| Other | `git` | `curl` |

One machine can be both. A small setup needs nothing else.

These connections must be possible. Everything else can stay closed.

| From | To | Port | Needed for |
| --- | --- | --- | --- |
| Your browser | Control plane | 443 TCP | The console |
| Game hosts | Control plane | 443 TCP, or 80 TCP with a private certificate | Downloading the agent, only when you run the install command |
| The internet | Control plane | 80 and 443 TCP | Only for a public certificate |
| Control plane | Game host | 9443 TCP | Managing the host, unless it is [behind a firewall](#a-host-behind-a-firewall) |
| Game host | Control plane | 51821 UDP | Only for hosts [behind a firewall](#a-host-behind-a-firewall) |
| Game host | Game host | 51820 UDP | WireGuard, only if a proxy and its servers are on different hosts |
| Players | Game host | 25565 TCP, or the port you choose | Playing |
| Players | Game host | 19132 TCP and UDP, or the port you choose | Playing on a Bedrock server |
| Consoles in the same network | Game host | 7551 UDP | [Finding a Bedrock server](#find-a-bedrock-server-from-a-console), if you want that. Never open it to the internet |
| Bedrock players | Game host | 19132 TCP and UDP, or the port you choose | [Joining through a proxy](#let-bedrock-players-join), if you want that |
| Control plane | The internet | 443 TCP | Sending [alerts](#get-alerts), if you turn them on |
| Both | The internet | 443 TCP | Downloading images, Minecraft, plugins and packages |

If your hosts already share a private network and you use that instead of WireGuard, they need ports 25600 to 25699 TCP between each other, and not 51820.

## Install the control plane

**1. Choose its address.** Your browser and your game hosts must be able to reach it.

| Address | Certificate | Good for |
| --- | --- | --- |
| A domain that points to the machine, such as `panel.example.com` | A public one, made and renewed for you | Reaching the console from anywhere. Ports 80 and 443 must be open to the internet |
| The machine's IP address, or a name in your own network | One that the machine makes itself. Your browser warns once | A home or office network |

**2. Download and install.** Run this on the machine:

```
git clone https://github.com/dustinlbarnett/craftmatrixv2.git craftmatrix
cd craftmatrix
sudo ./craftmatrix install
```

It asks for the address, shows what it is about to do and asks you to confirm. If Docker is missing on Ubuntu or Debian, it offers to install it. On other systems, [install Docker Engine](https://docs.docker.com/engine/install/) first. It then downloads the finished images of your version. If there are none, it builds them on your machine, which takes a few minutes. To always build them yourself, add `--build`. It ends like this:

```
The control plane runs. Open https://192.168.1.10
Your browser warns about the certificate, because this machine made it. The install guide shows how to trust it.
Setup token for the first admin: KXZINXTZCXLSZV4K2V2YPUH4TC
```

**3. Create your account.** Open the address. Enter the setup token, a user name and a password. Then sign in and scan the picture with an authenticator app, such as Google Authenticator, 1Password or Aegis.

**Save the recovery codes.** If you lose your phone and there is no second admin, they are the only way in.

At later sign-ins, tick **Trust this device for 30 days** next to the code, and that browser then asks only for your password. **Your account** has a button that makes all your devices ask for a code again.

To see the setup token again, run `sudo ./craftmatrix token`.

### Trust a private certificate

You only need this if the machine made its own certificate. You can also accept the browser's warning.

Run this in the `craftmatrix` folder. It writes the file `craftmatrix-ca.crt`:

```
sudo docker compose --project-directory deploy cp caddy:/data/caddy/pki/authorities/local/root.crt craftmatrix-ca.crt
```

Copy that file to your computer and add it to the trusted root certificates:

- **Windows:** open the file, choose Install Certificate, Local Machine, then the store Trusted Root Certification Authorities.
- **macOS:** open the file in Keychain Access, then set it to Always Trust.
- **Firefox:** Settings, Certificates, View Certificates, Authorities, Import.
- **Android:** open Settings, search for **CA certificate**, and choose the file.
- **iPhone and iPad:** open the file, then install the profile in Settings, General, VPN & Device Management. Then turn it on in Settings, General, About, Certificate Trust Settings.

### Use your own certificate

Put `cert.pem`, with the full chain, and `key.pem` into `deploy/certs/`, then run:

```
sudo ./craftmatrix install --certificate files
```

After you replace the files, run `sudo docker restart craftmatrix-caddy-1`.

### Use Cloudflare's proxy

The console works behind Cloudflare's proxy, the orange cloud, and needs no setting for it. The audit log and the limits for sign-in still use the real address of each visitor. Someone who goes around Cloudflare cannot make up an address.

1. Install with a domain and a public certificate while its DNS record is still **DNS only**. Open the console once to see that the certificate works.
2. In Cloudflare, open **SSL/TLS** and set the encryption mode to **Full (strict)**. With **Flexible**, the browser reports too many redirects.
3. Set the console's DNS record to **Proxied**.

- **Ports:** keep 80 and 443 open. Cloudflare and the renewal of the certificate need them.
- **Hosts behind a firewall:** the proxy does not carry WireGuard. Add a second name such as `direct.example.com` that stays **DNS only**, and enter it with the port under **Settings**, **Hosts behind a firewall**: `direct.example.com:51821`.
- **Players:** the address that players join with must stay **DNS only**, because this proxy does not carry Minecraft. Also give each game host its IP address in the console, and not a proxied name.
- **Large files:** Cloudflare refuses [uploads over 100 MB](https://developers.cloudflare.com/support/troubleshooting/http-status-codes/4xx-client-error/error-413/) with the Free and Pro plans. The console sends large files in pieces of 32 MB, so this limit does not affect it.

### Install the console as an app

The console can have its own icon and window on a computer or phone. The browser must trust the certificate, so [do that first](#trust-a-private-certificate) if the machine made its own. Open the console, then:

- **Chrome and Edge on a computer:** choose the install icon in the address bar.
- **Android:** choose **Install** in the notice at the top. If there is no such button, open Chrome's menu, choose **Add to Home screen**, then **Install**.
- **iPhone and iPad:** in Safari, choose **Share**, then **Add to Home Screen**.
- **Safari on a Mac:** choose **File**, then **Add to Dock**.

The app may ask you to sign in once more. It needs a connection to the control plane, like the console in the browser.

## Add a game host

**1. Describe the host.** In the console, open **Hosts**, then **Add host**.

- **Name** is only for you.
- **Address** is where the control plane reaches the host. If the control plane runs on the same machine, enter that machine's IP address in your network, not `localhost`.
- **Private network:** keep "No, set one up" unless your hosts already share a network that only you control. With one host, it makes no difference.

**2. Run the command.** The console shows a command that looks like this. Copy it with the button and run it on the host:

```
curl -fsSLO https://panel.example.com/api/v1/install/install.sh && echo "3f1c...  install.sh" | sha256sum -c && sudo sh install.sh --from https://panel.example.com --control-plane-ca 9b1f... --network wireguard --subnet 10.213.0.0/24
```

It checks the host first. Then it lists every change and waits for your answer:

```
install.sh: OK
Downloading the agent 0.1.0 from https://panel.example.com
Checking this host

The installer will make these changes:
  - Install these packages from the system's own sources: docker.io nftables
  - Create the user craftmatrix, which may use Docker. On any Linux system, that is as powerful as root
  - Install /usr/local/bin/craftmatrix-agent and the services craftmatrix-agent and craftmatrix-net
  - Write the settings to /etc/craftmatrix, and keep data in /var/lib/craftmatrix
  - Accept the agent port 9443 from anywhere. Certificates keep everyone but the control plane out
  - Let the control plane update the agent, which runs an installer like this one as root
  - Create a WireGuard key and the connection craftmatrix0 on UDP port 51820, in the range 10.213.0.0/24
  - Block the ports 25600-25699 for everything outside that connection
  - Ask for the one-time token from the console, and wait for the control plane

Continue? (y/n):
```

**3. Paste the token** from the console when the installer asks. It stays invisible while you paste. It works once and for one hour. The console can give you a new one.

**4. Wait for "Connected".** It appears in the terminal and in the console, usually within seconds:

```
Connected. This host is ready, and the console now shows its state
```

You can run the same command again at any time. It continues where it stopped, repairs what is missing and leaves servers alone.

### A host behind a firewall

For a host that nothing from outside can connect to, such as one behind a home router or a company firewall. It opens the connection to the control plane by itself, through WireGuard, and needs no open port.

1. Open **UDP port 51821** at the control plane, for example at its router or hosting provider. The control plane only listens there. It never connects to the host.
2. In the console, choose **Add host** and tick **This host is behind a firewall or router that blocks incoming connections**. The page shows which address the host will connect to. If it is not right, for example because the name goes through [Cloudflare's proxy](#use-cloudflares-proxy), change it under **Settings**, **Hosts behind a firewall**.
3. Go on as usual with the command and the token. The host must allow outgoing UDP to that port.

- **Players** cannot join servers on such a host directly. Put them behind a proxy on a host that players can reach. That proxy's host needs UDP port 51820 open.
- **A proxy and its servers behind different firewalls** work too. Their traffic then goes through the control plane, so it needs the bandwidth, and players are cut off while it is down.
- **A host that you already have** can be switched: choose **Edit** on its page, tick or untick the option, and run the command that the console shows on the host once more. If you only want to connect it to a proxy on another host, update the agent there, too.
- **Another port:** `sudo ./craftmatrix install --wireguard-port 4000`.

### Docker or Podman

The installer uses the one that the host already has. If there is none, it asks.

| | Docker | Rootless Podman |
| --- | --- | --- |
| Rights | The agent's user is as powerful as root | The agent's user has no special rights |
| Player addresses | Servers see the real IP address of players | Servers can see an internal address instead, so IP bans do not work |
| Choose it for | Proxies, and servers that players join directly | Servers behind a proxy, where security matters most |

### A host that cannot download from the control plane

In step 2, choose **The host cannot reach the control plane** and download the file for the host's processor. Copy it to the host and run:

```
tar -xzf craftmatrix-install-amd64.tar.gz
sudo sh install.sh --control-plane-ca 9b1f... --network wireguard --subnet 10.213.0.0/24
```

Use the options from the end of the command in the console, without `--from`. A host [behind a firewall](#a-host-behind-a-firewall) still needs `--from`, because the installer has to send its WireGuard key there.

### Accept only the control plane on the agent port

Certificates already keep everyone else out. To close the port for them as well, add the control plane's address to the command: `--control-plane 203.0.113.5`. If that address changes later, run the command again with the new one.

## Your first server

1. Open **Servers**, then **New server**, and choose the template **Velocity**. This is the proxy that players connect to. Give it port 25565.
2. Choose **New server** again with the template **Paper**. It goes behind the proxy from step 1 by itself, unless you have more than one. Then choose it under **Proxy**. Tick **Players can land here**.
3. The first start takes a few minutes, because the host downloads Minecraft. Then connect in the game to the address of the host.

One server without a proxy works, too: choose **Directly** and a port for it.

### One server for Java and Bedrock

The template **Java and Bedrock** does all of this in one go, for players of both editions. It makes a proxy and a Paper server on the same host, puts the server behind the proxy, and installs Geyser and Floodgate on the proxy.

1. Choose **New server**, then **Java and Bedrock**, and give it a name.
2. Choose the host, and check the **Address for Bedrock players**. The game connects to exactly this address. The address of the host in your own network is enough for players at home. For players from the internet, it has to be the public address or a domain name.
3. Accept the EULA and deploy. The proxy starts first, and then the server. If only the server fails, the proxy stays, and you can put another server behind it.

The proxy needs the ports 25565 for TCP, and 19132 for TCP and UDP. For players from the internet, forward them at your router. [Let Bedrock players join](#let-bedrock-players-join) has more about what these players need.

**In your own network**, Minecraft: Java Edition lists the proxy by itself, below the servers on the **Multiplayer** page. This is on unless you clear **Show on the local network**, and other proxies have it in their **Settings**. The host has to be in the same network as the players. For a virtual machine, set the network adapter to **bridged**. Guest Wi-Fi and VLANs keep the two apart.

**Bedrock games do not list the proxy.** Players on phones and Windows add it once by its address and port. Consoles cannot do that, so for them, tick **Show it to Xbox, PlayStation and Switch**, which works through a [spare account](#players-on-xbox-playstation-and-switch). A [Bedrock server](#a-bedrock-server-with-add-ons) can show itself to them without one, but Java players cannot join it.

## Let Bedrock players join

People with the Bedrock edition, the one for phones, tablets and the Microsoft Store, can play on your Java servers through a proxy. Open the proxy, choose **Servers**, then **Let them join**. This installs [Geyser and Floodgate](https://geysermc.org/) and sets them up. Your servers need no plugins for it.

- **Give the public address of the host.** The game connects to exactly this address or domain name, so a private address only works in your own network.
- **Open the port for TCP and UDP**, 19132 by default, at your router or hosting provider. The game needs both.
- **Players need no Java account.** Their names start with a dot, such as `.Steve`. The pages for bans and whitelists do not take such names yet. Use the server's **Console** for them, with `ban .Steve`, once they have joined.
- **The proxy needs 768 MB of memory**, because Geyser uses about 350 MB. A smaller proxy gets that much by itself, if the host has it. A machine with 1 GB of memory is too small.
- **iPhones and iPads may not be able to join.** Their game can ask for a domain name with a certificate, which the console does not set up.
- **Geyser follows the game.** After an update of the Bedrock edition, players may have to wait for a new Geyser. Update it on the **Plugins** page of the proxy.

If the proxy does not start with it, everything goes back to how it was.

### Players on Xbox, PlayStation and Switch

Consoles have no button to add a server. Tick **Show this proxy to Xbox, PlayStation and Switch** in the same dialog, and the proxy appears there as the game of a friend. This installs [MCXboxBroadcast](https://github.com/MCXboxBroadcast/Broadcaster), which needs a Microsoft account of its own.

1. Make a **spare Microsoft account** for it, with a gamertag that players recognize. Microsoft may ban the account, because this is not an official way to join. Never use your own.
2. After the restart, the page shows a code. Open [microsoft.com/link](https://www.microsoft.com/link), enter it and sign in with the spare account. A code is good for 15 minutes, and a restart of the proxy gives a new one.
3. Players add that account as a friend on Xbox Live. The proxy is then in their list of friends in the game.

Players on consoles usually also need the online subscription of their console. The sign-in is kept in `plugins/Geyser-Velocity/extensions/mcxboxbroadcast/cache.json` on the proxy and in its backups, so keep those to yourself. To use another account, delete that file on the **Files** page and restart the proxy.

## Portals in a lobby

Players can walk through portals in your lobby to get to your other servers. Each server behind the same proxy gets a portal by itself. The portal shows the name and how many people play there, and it is closed while the server is down.

1. Open the lobby, choose **Portals**, then **Turn on portals**. This installs a small plugin that is part of CraftMatrix, and restarts the lobby. It must be a server with Paper for Minecraft 1.20 or newer, behind a proxy.
2. Join the lobby as an operator. Look at the floor where a portal should stand, and enter `/portals add`. It needs a space 4 blocks wide and 4 blocks high.
3. Do this for a few more spots than you have servers. New servers fill them by themselves.

Look at a portal and enter `/portals set survival` to choose its server, or `/portals remove` to bring back the blocks from before. On the **Portals** page, you can leave out servers that should have none.

A new server still restarts the proxy once, as before, so that the proxy knows it. The lobby does not restart.

## Protect a server from changes

In a lobby, players should look around but leave everything as it is. Protect it, and only operators can change its worlds.

1. Open the server, choose **Settings**, then **Protect server**. This installs a small plugin that is part of CraftMatrix, and restarts the server. It must be a server with Paper for Minecraft 1.20 or newer.
2. Make yourself an operator on the **Players** tab, so that you can still build. Everyone else can only look around.

- **Players can still** walk, use doors, gates, buttons, pressure plates and portals, open crafting tables and their own ender chest, and ride minecarts.
- **Players cannot** break or place blocks, open chests, use levers and trapdoors, take things from item frames and armor stands, or hurt animals.
- **Nothing else changes the world either:** explosions leave all blocks, fire does not spread, and mobs take and trample nothing. Plants still grow, and what you built with redstone still works.
- **Players can still fight each other.** To stop that, turn off **Players can fight each other** on the same page.
- **It covers the whole server**, including the Nether and the End. To let some players build without being operators, give them the permission `craftmatrix.build` with a plugin for permissions.

To let everyone build again, choose **End protection**.

## A live map

See your world from above, with everyone who plays. It works for Java servers with Paper 1.20, Fabric 1.21, Forge 1.20 or NeoForge 1.21 and newer, as long as BlueMap has a version for them. Bedrock servers have no map.

1. Open the server, choose **Map**, then **Turn on map**. This installs [BlueMap](https://bluemap.bluecolored.de/), and Fabric API on a Fabric server that lacks it.
2. Accept the Minecraft EULA. BlueMap downloads the game from Mojang to know the color of each block, so you need to own Minecraft: Java Edition.
3. After the restart, the map fills by itself. A large world can take hours at first and keeps one processor core busy.

- **Operators and Admins see it**, and nobody else. It shows spectators and invisible players too.
- **The host needs the internet** for the first start with the map.
- **New worlds appear after a restart.** The Nether and the End of a new server are on the map from its second start.
- **On Paper before Minecraft 26.1, extra worlds of plugins** such as Multiverse are not on the map. Worlds of mods and data packs are.
- **Backups leave the map out.** It is drawn again after a restore. Turning the map off deletes it.

If you installed BlueMap yourself, it stays as it is, and the map cannot be turned on next to it. Remove it first, with its folder under **Files**.

## A Bedrock server with add-ons

Minecraft on phones, consoles and Windows is the Bedrock edition. It has its own servers, and those run add-ons.

1. Open **Servers**, then **New server**, and choose the template **Bedrock**. It gets the newest version of the game, because the games of players update by themselves.
2. On the page **Settings**, fill in **Address for players**. For players from the internet, this is the public IP address of your network. Without it, the server names an address that may only work at home. A server has one such address, so choose the one that your players use.
3. If the host is behind a router, forward the port 19132 for TCP **and** UDP.
4. Open the page **Customizations** of the server and choose **Add** beside **Add-ons**. Download a `.mcaddon` or `.mcpack` file from [CurseForge](https://www.curseforge.com/minecraft-bedrock/addons) or [MCPEDL](https://mcpedl.com/addons/), and choose it there. No key or account is needed. For a file on another site you can also paste a direct link under **Add-ons and packs**. CurseForge and MCPEDL do not let programs take files from their sites, so links to them do not work there. Then restart the server. Players get what they need from it when they join.

A new server can also start with add-ons: choose files or paste a link right below the template **Bedrock**, or choose **A new Bedrock server** when you pick an add-on.

A file can have up to 1 GB. Every player downloads the resource packs before joining, so large ones make the first join slow and use the upload bandwidth of the host.

**Open add-ons from your computer.** If you [installed the console as an app](#install-the-console-as-an-app) with Chrome or Edge, it can open the files that you downloaded: open the file with CraftMatrix, for example with a right click and **Open with**. The browser asks once if CraftMatrix may do that. An app that you installed earlier learns this some time after an update.

**An API key from CurseForge is optional.** With one, you can search CurseForge in the console and add files without a download. Without one, everything works with files that you download yourself. For modpacks, that is the [server pack](#a-server-from-a-curseforge-modpack).

Some add-ons need the experiment **Beta APIs**. The page says so, and turns it on for the world. This cannot be undone, so make a backup first.

**After an update of the game**, players may not get in until the server has the same version. The **Updates** page tells you, and **Change version** in the settings of the server installs it.

A Bedrock server has a whitelist and operators but no bans, and it cannot be behind a Velocity proxy. Its hosts must reach `www.minecraft.net`, from where they download the server. The server also signs in to Minecraft's online services, and stops after a minute if it cannot reach them. An agent from before Bedrock servers has to be updated first, on the page of its host.

### Bring a Bedrock world

A world from the Bedrock game becomes a new server, or replaces the world of a Bedrock server that you have.

1. In the game, on a phone, tablet or Windows computer, choose the pencil next to the world, and then **Export World** at the bottom of its settings. On an iPad or iPhone, save it to the app **Files**. You get a file that ends in `.mcworld`.
2. In the console, open **Servers** and choose **Import**. Choose **A world**, the host and the file.
3. Choose **A new server** or **A server you have**.

- **The one who made the world loses what they carry.** The game keeps their inventory and position in a place of its own, which a server does not read. Let them put their things into a chest before the export. Other players keep theirs.
- **Versions.** A new server gets the newest version of the game. A world cannot go to a server with an older version, so change the version of that server first. A world that moves to a newer version cannot go back.
- **Add-ons in the world come with it.** When you replace a world, the add-ons of the old one go with it.
- A Bedrock world cannot go to a Java server, or the other way round.

### Find a Bedrock server from a console

Xbox, PlayStation and Switch have no field for the address of a server. In the same network, they can list it by themselves: tick **Show on the local network** in the **Settings** of the server and restart it. The server then appears in the game among the LAN games. Several servers on one host can do this at the same time.

- **The host must be in the same network as the console.** For a virtual machine, set the network adapter to **bridged**, not NAT, so that your router gives it an address of its own. Guest Wi-Fi, VLANs and client isolation keep the two apart.
- **The game and the server need the same version.**
- **Players still sign in with their Microsoft account**, and the whitelist applies as usual. The console may need its subscription for online play.
- **A firewall on the host** has to let UDP port 7551 and the port of the server through. The installer and agent updates open 7551 in ufw and firewalld. For another firewall, do it yourself, but never forward 7551 at your router.
- **The agent must be up to date.** The page of the host offers the update.

## A server from a CurseForge modpack

Many authors offer a **server pack** next to their modpack, a `.zip` file with the mods inside. CraftMatrix makes a server from it, without a key or an account.

1. Open **Browse**, choose **Java only**, then **Modpacks**, and choose **Browse CurseForge**. The site opens in a new tab.
2. Open a pack there, choose a version under **Files**, and download its server pack. The normal download of a modpack does not work here, because it only lists the mods.
3. Choose the file on the page **Modpacks**. CraftMatrix finds out which loader and which version of Minecraft it needs, and asks you if the file does not say.
4. Go through the steps, and create the server. Players install the same version of the modpack in their CurseForge app.

Packs for Fabric, Forge and NeoForge can run, but not those for Quilt. Some server packs only contain a script that downloads the mods. They do not work, because CraftMatrix never runs scripts from a pack. If a pack has no server pack that works, look for it in the search on the same page, or add a CurseForge key.

## Update a modpack

The page **Updates** shows when a modpack from Modrinth, or from CurseForge with a key, has a newer version. Choose **Update modpack** there, or under **Customizations** > **Mods** of the server.

1. Read on the page of the pack whether old worlds still work with the new version, and tell your players. They cannot join until they have the same version in their game.
2. Choose the version, and look at what changes. For a server pack that you downloaded, choose the newer file instead.
3. Start the update. CraftMatrix downloads everything first, then stops the server, makes a backup, updates it and starts it. If it does not start, everything goes back to how it was.

Mods that you added stay, and those that you left out stay out. Settings files that you edited stay too, unless the new version changes the same file. Yours is then in the folder `before-modpack-update` on the **Files** page, so you can copy your changes over.

To go back later, restore the backup from before the update. It is kept for 7 days.

## See who is online and kick a player

Open a server and choose **Players**. **Online now** lists everyone who plays on it, and **Kick** disconnects a player, with a reason if you give one. Operators can do that too. A kicked player can join again, so ban them to keep them out. Players on a proxy are listed on the server that they are on.

## See who played and for how long

Open a server and choose **Players**. **Player history** lists everyone who played on it, with when they were last on, for how long they played and how often they came. Choose a time range or search for a name. **Visits** shows each time that somebody joined and left, for one player or for all of them, so you can see who was on last night. Operators can see this too.

- **Where it comes from:** CraftMatrix reads the log of each server every minute. The first time, it goes back as far as the log does, which is 30 days or less. After that, the history is kept until you remove the server.
- **Names only:** a player who changes their name counts as a new one. Addresses are not stored.
- **Moments that are not exact:** if a server was killed while CraftMatrix was off, or a part of its log was lost, visits end when the log last showed a sign of the server.

## Send commands to a server

Open a server and choose **Console**. Type a command under the log and press Enter, for example `time set day`. The answer appears in the log, and the up arrow brings back earlier commands.

- **Only Admins can send commands**, because a command can make anyone an operator in the game. Operators see the same page as **Logs**, without the field. The audit log shows each command, so do not type passwords.
- **Stop and restart with the buttons.** The console refuses these two commands, because CraftMatrix would take the server for crashed.
- **Proxies take no commands.**

## Ban or whitelist players on all servers

Open **Bans and whitelist** to ban a player everywhere, or to let someone join every server whose whitelist is on. Running servers follow within seconds, and the others once they run. New and imported servers get the lists too.

- **The whitelist only works where it is on.** It is off at first. Turn it on in the **Settings** of each server.
- **One server can have more of its own.** Add names on its **Players** page. Tick **On all servers** there to use a name everywhere. The globe next to a name uses it on all servers.
- **Remove a name in the console, not in the game.** An unban in the game only lasts until that server starts again. Removing a name from the list for all servers removes it from every server.
- **A ban in the game only counts on that server**, until you use it on all servers.

## Add data packs and a resource pack

Open a server and choose **Customizations**. It lists what the server has, and **Add** leads to more of each type. Browse Modrinth and CurseForge there, or upload a `.zip` file. You can also open **Browse** in the menu and choose the server at the end, which works for plugins and mods too. Changes count from the next restart on.

- **Data packs** change the game, and players need nothing for them. Turn one off to try the server without it. Some packs change the world for good, so back up first.
- **The resource pack** changes how the game looks. Players are asked to download it when they join. A server offers one at a time, and you can require it.

**Players need a way to the pack.** They get packs from Modrinth directly from there. Uploaded packs and those from CurseForge come from your control plane, so players must reach its address on port 80 or 443. The page shows which address that is. If only your own network reaches it, players elsewhere can only get packs from Modrinth. With a private certificate, players use plain HTTP on port 80, because the game refuses such a certificate. The game checks that the file is the right one.

## Run servers at set times

Open **Groups and schedules** and choose **New schedule** to start, stop, restart or back up a server or a group at set times. To run a server only in the evening, make one schedule that starts it and another that stops it.

- **Warn players for** counts down in the game before a stop or restart. The countdown begins at the set time, and is left out when nobody is online.
- **A group** goes one server at a time, in its order. If one server does not start or stop, the others still do. Only a restart ends there.
- **Send a command** types a command into the server, such as `say The event starts now`. In a group, every server that is running gets it. Only Admins can make such a schedule, because a command can make anyone an operator. **Past runs** shows what the server answered.

## Back up your servers

Open a server or proxy in the console and choose **Backups**, then **Back up now**. The backup holds the world, plugins and all other files. Players can go on playing while it is made.

To back up every night, open **Groups and schedules**, choose **New schedule** and then **Back up**. **Backups to keep** says how many of each server stay. Older ones of that schedule are deleted.

**Restore** replaces all files of the server with those of the backup. The console backs up the current files first, unless you turn that off, and keeps them for 7 days. If the server does not start with the backup, its files from before return.

**To bring back only a part,** choose **Look inside** beside a backup:

- **Players** gives one player back their inventory, ender chest, experience, health and place, and also their advancements and statistics. The server keeps running and nobody else loses anything. A player who is online is disconnected for a moment. Bedrock servers keep their players inside the world, so this is only for Java servers.
- **Files** brings back single files or folders, such as the settings of a plugin. The page shows what is different on the server now. Files of a world need a restart. Files that the console manages, such as `server.properties`, are changed on their own pages instead.

**At first, the backups are only on the same machine as the server.** If its disk breaks, both are gone. Add [cloud storage](#cloud-storage-for-backups), and copies are kept there too. An Admin can also **Download** a backup and keep it somewhere else. Keep the file private, because it contains secrets.

The folder on the host is `/var/lib/craftmatrix/agent/backups`. You can mount another disk there, which has to belong to the user `craftmatrix`. The disk with the server needs room for a second copy of its files during a restore.

### Move or copy a server

Open the server and choose **Move to another host** or **Copy server** under **More actions**. Update the agents of both hosts first, if the console offers that. The new host needs free disk space for twice the files of the server.

- **A move** stops the server, sends its files to the new host and starts it there. Its settings, plugins, groups, schedules and backups stay with it. It is offline until all files have arrived. If something fails before it runs on the new host, it starts again on the old one. The old files are kept under **Backups and data** for 7 days. Players who join directly need the new address, and its port must be open on the new host.
- **A copy** is a server of its own with the same world, plugins, files and settings. The first one keeps running.

The files go from one host to the other through the control plane, so its connection sets the speed. Proxies cannot be moved or copied. Make a new one, and assign the servers to it.

### Cloud storage for backups

CraftMatrix can copy backups to a bucket at any provider that speaks the S3 protocol. Each provider charges for what you store there.

**1. Make a bucket and a key at the provider.** Keep the bucket private. Give the key access to that one bucket only.

| Provider | Key | What the console asks for |
| --- | --- | --- |
| Amazon S3 | An access key of an IAM user with the policy below | The region, such as `eu-central-1` |
| Backblaze B2 | **Application Keys**, **Add a New Application Key**, with your bucket and **Read and Write** | The region, which is the middle of the bucket's endpoint, such as `us-west-004`. The master key does not work |
| Cloudflare R2 | An API token with **Object Read & Write** for your bucket. You need its Access Key ID and Secret Access Key | The account ID. For a bucket in the EU jurisdiction, add `.eu` to it |
| Wasabi, DigitalOcean Spaces | An access key that can read, write and delete in the bucket | The region, such as `eu-central-2` or `fra1` |
| Any other, also on your own machine | The same | The full endpoint and the region that its documentation names |

The policy for Amazon S3, with your bucket's name in place of `my-backups`:

```
{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Action": ["s3:PutObject", "s3:GetObject", "s3:GetObjectVersion", "s3:DeleteObject", "s3:DeleteObjectVersion", "s3:AbortMultipartUpload"],
    "Resource": "arn:aws:s3:::my-backups/*"
  }]
}
```

**2. Add it to CraftMatrix.** Open **Settings**, then **Cloud storage for backups**, and choose **Add storage**. CraftMatrix stores, reads and deletes a small test file before it saves anything. The control plane and every host that has backups must be able to reach the provider.

**3. Use it.** Choose the storage under **Copy to cloud storage** in **Back up now** or in a schedule. To copy a backup that you already have, choose the cloud button beside it.

- If you turn off **Keep it on the host too**, the file on the host is deleted once its copy is complete.
- With a storage, **Backups to keep** counts only backups whose copy is complete, so a problem with the provider never costs you the last good one. Until it is solved, more backups stay on the host.
- A copy that fails is tried again after 15 minutes, 1 hour and 4 hours. After that, the backup shows **Copy failed**, and an Admin can try again.
- A backup with a complete copy can be restored on any host, also when the host it was made on is gone.
- An **Upload limit** keeps enough of the connection free for players.
- Deleting a backup deletes its copy too. Do not use a bucket that forbids deleting, such as one with Object Lock.
- The copies are not encrypted by CraftMatrix, and hold the same secrets as the server's files. Anyone who can read the bucket can read them.

## Get alerts

The **Alerts** page lists what is wrong right now, and can tell you when you are not looking. Each phone, computer and Discord channel can receive all of these or only some:

- **Offline:** a server crashes, stops by itself or does not respond, or a host cannot be reached for 2 minutes.
- **Performance:** the CPU or memory of a host, or the CPU of a server with a limit, is over 90% for 5 minutes, a disk is 90% full, or a Java server lags: it runs below 15 of its 20 ticks per second (TPS) for 5 minutes. An Admin can change these numbers.
- **Failures:** a backup, its copy to cloud storage or anything else on a schedule fails.

You hear again when the problem is over.

**On a phone or computer:** open **Alerts** there and choose **Turn on**. The browser must trust the certificate, so [do that first](#trust-a-private-certificate) if the machine made its own. On an iPhone or iPad, [install the console](#install-the-console-as-an-app) and open it from the Home Screen, because Apple allows it only there. The control plane does not have to be reachable from the internet. Signing out ends the alerts on that device.

**In Discord:** open the settings of a channel, choose **Integrations**, then **Webhooks**, and make a webhook. Copy its address and add it under **Alerts** as an Admin. Everyone in that channel sees the names of your servers and hosts.

If the control plane itself is down, or has no internet, it cannot tell you. For that, use an outside service that checks the address of the console, if the internet can reach it.

## Back up and restore the control plane

```
sudo ./craftmatrix backup
```

This saves accounts, hosts, settings, history, the resource packs that players download and all keys in one file in `backups/`. **Keep a copy on another machine, and keep it private.** Without the keys, you would have to connect every host again.

This backup does **not** contain worlds. [Back up your servers](#back-up-your-servers) as well.

To back up every night at 4:00, run `sudo crontab -e` and add this line with your own folder:

```
0 4 * * * /home/me/craftmatrix/craftmatrix backup
```

Old backups are not deleted by themselves.

To restore a backup, on the same machine or a new one, download CraftMatrix as in the installation and run:

```
sudo ./craftmatrix restore craftmatrix-20270101-040000.tar.gz
```

This replaces everything the control plane knows. Hosts reconnect by themselves. Use the same version as the backup or a newer one.

## Update

```
sudo ./craftmatrix update
```

It makes a backup, downloads the newest version and restarts the control plane. Game servers keep running. Finished images appear up to half an hour after a change. Until then, the update builds them on your machine.

The **Updates** page of the console says when a newer version of CraftMatrix is ready, and which servers, plugins and agents are out of date. It checks every 6 hours. The control plane must reach `ghcr.io` and `pkg-containers.githubusercontent.com` for its own version, and `fill.papermc.io`, `meta.fabricmc.net`, `files.minecraftforge.net`, `piston-meta.mojang.com` and `net-secondary.web.minecraft-services.net` for the servers.

Afterwards, the console marks the hosts whose agent is older. Choose **Update agent** there, or on the **Updates** page, where **Update all agents** updates several hosts at the same time. The control plane sends the new version to the host and restarts the agent, which takes about a minute. Game servers keep running. If the new version does not start, the old one comes back, and the console says why.

A host that was added before the console had this button needs the command one last time: choose **Show the command** and run it on the host. The command also repairs an agent that no longer answers. You find it on the host's page under **Update or repair the agent**.

## Change, move or remove

| You want to | Do this |
| --- | --- |
| Change the console's address, certificate or ports | `sudo ./craftmatrix install --address new.example.com`. `sudo ./craftmatrix` lists all options |
| Move the control plane to another machine | Back up, run `sudo ./craftmatrix stop` on the old machine, and restore on the new one. If the address differs, run `sudo ./craftmatrix install --address ...` there. If you used `--control-plane` on a host, run its command again with the new address |
| Give a host a new IP address | Open the host in the console, choose **Edit**, and enter it |
| Connect a rebuilt host, or one with a lost certificate | Open the host, choose **Enroll again**, and run the command with `--enroll-again` at the end |
| Remove a host | Remove its servers in the console, then run `sudo craftmatrix-agent uninstall` on the host, then **Remove host** in the console |
| Remove the control plane | `sudo ./craftmatrix uninstall`. Its data stays, unless you add `--delete-data` |

`sudo craftmatrix-agent uninstall` stops the servers cleanly and removes the agent. Worlds, backups and stored logs stay on the host, unless you add `--delete-data`.

## Problems and fixes

### Control plane

| Message or problem | Fix |
| --- | --- |
| `Docker is missing` | [Install Docker Engine](https://docs.docker.com/engine/install/), then run the command again |
| `Docker Compose 2 is missing` | Install the package `docker-compose-v2` (Ubuntu) or `docker-compose-plugin` (Docker's own packages) |
| `another program uses port 443` | Stop that program, or choose another port, such as `--https-port 8443`. A public certificate needs 80 and 443 |
| `there are only ... MB free for Docker` | Free up disk space. `sudo docker system prune` removes what no container uses |
| `It could not be downloaded, so it is built here` | Nothing to fix. The images of this version are not published yet, or the machine cannot reach `ghcr.io` |
| `the build failed` | Read the lines above it. Usually the machine has no internet access or too little memory. Run the command again |
| `only ... MB of memory is free` | Other programs use the memory. [Add swap](#add-memory-to-a-small-machine), or use a larger machine |
| `the control plane did not start` or `the database did not start` | The last messages are above the error, and `sudo ./craftmatrix logs` shows more. Often the machine has too little free memory, which `free -h` shows under `available`. Then run `sudo ./craftmatrix install` again. It continues safely |
| `Copy failed` beside a backup | The text below it says why. Check that the key is still valid and the bucket still exists, and that the host can reach the provider. Then choose the cloud button to try again |
| `CurseForge does not accept this API key` | [Apply to CurseForge for a key](https://support.curseforge.com/support/solutions/articles/9000208346-about-the-curseforge-api-and-how-to-apply-for-a-key) and paste it into the console as it is, without quotes or doubled dollar signs. It usually starts with `$2a$10$` and has 60 characters. A token from the site for authors does not work |
| `CurseForge refused the saved key`, or it `refuses to search with it` | The key is replaced or turned off, or CurseForge does not let it search. Keys that anyone can make in its console for game studios may not search, and making a new one there does not help. [Apply to CurseForge for a key](https://support.curseforge.com/support/solutions/articles/9000208346-about-the-curseforge-api-and-how-to-apply-for-a-key) instead. The reason that CurseForge gives is in the log: `sudo ./craftmatrix logs api` |
| `a database of an earlier installation is still here` | The settings in `deploy/.env` are gone. Restore a backup, or delete the old data as the message says |
| `another program uses port 51821`, or `address already in use` for it | Choose another one with `--wireguard-port`. Hosts behind a firewall that are not connected then need their install command again |
| The browser does not reach the console | Check the address, and that no firewall blocks port 443. `sudo ./craftmatrix status` shows whether everything runs |
| The browser says that the domain's certificate is wrong | The domain must point to this machine, and ports 80 and 443 must be open to the internet. `sudo ./craftmatrix logs caddy` names the reason |
| The browser reports too many redirects behind Cloudflare | Set Cloudflare's encryption mode to [Full (strict)](#use-cloudflares-proxy) |
| "Too many attempts" when signing in | Wait up to 15 minutes |
| Codes from the app are refused | The clock of the control plane or of your phone is wrong. Codes depend on the time |

### Add memory to a small machine

If the machine cannot get more memory, a swap file lets it use some of its disk instead. It is slower, but keeps Linux from ending programs. This adds 2 GB:

```
sudo fallocate -l 2G /swapfile
sudo chmod 600 /swapfile
sudo mkswap /swapfile
sudo swapon /swapfile
echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
```

The last line keeps it after a restart.

### Installer on a game host

| Message or problem | Fix |
| --- | --- |
| `curl: (7)` or `could not be downloaded` | The host cannot reach the control plane. Open the port from [the table above](#what-you-need), or [copy the file over](#a-host-that-cannot-download-from-the-control-plane) |
| `The agent was not updated` | The text below it says why. The old version still runs, so you can choose **Try again**. If the host stays offline, run the command from **Update or repair the agent** on it. `sudo journalctl -u craftmatrix-update` on the host shows every step |
| `the token is from another control plane` | Copy the command and the token from the same page of the console |
| `install.sh: FAILED`, or `the agent program is not the one that belongs to this installer` | The control plane was updated since you copied the command. Copy it again. If it still happens, something changes downloads on the way, and you should find out what before you go on |
| `is not supported` | Use a Linux version from [the table above](#what-you-need) |
| `This host was not started with systemd` | The agent cannot run inside a simple container. Use a real or virtual machine |
| `Only ... MB of disk space is free` | Free up at least 2 GB, better 10 GB |
| `The clock is not synchronized` | `sudo timedatectl set-ntp true` |
| `No answer from ...` | Allow outgoing HTTPS to the sites it names. Without them, the host cannot download servers |
| `another program uses the agent port` | Stop that program. Or edit the host in the console, choose another agent port, and copy the command again |
| `another program uses the UDP port 51820` | The host has another WireGuard connection on this port. Move that one to another port |
| `Other programs use these ports of the backend range` | Only a warning. To avoid it, edit the host in the console, choose another range, and copy the command again |
| `which overlaps with the range` | Choose another range under **Settings** in the console, and copy the command again. This works until the first WireGuard host is connected |
| `this kernel has no WireGuard` | Use the kernel that came with the system, or a private network that your hosts already share |
| `this host has no address in ...` | The range you entered is not one of this host's networks. `ip address` shows them |
| `this host has several addresses in` | Enter the right one as the host's private address in the console, and copy the command again |
| `Rocky Linux has no Docker package` | Use Podman, or [install Docker Engine](https://docs.docker.com/engine/install/) first |
| `Podman ... is too old` | Add `--engine docker` to the command |
| `the servers on this host run in ...` | A host cannot change between Docker and Podman while it has servers |
| `rootless Podman cannot enforce memory limits` | Only a warning. To fix it, start the host with cgroups v2, which current systems do by default |
| `docker does not answer` or `podman does not answer` | `systemctl status docker` shows why. For Podman, restart the host and run the command again |
| `That is not a complete token` | Copy the token with the button in the console |
| `The control plane does not answer at UDP` | The host is set up as [behind a firewall](#a-host-behind-a-firewall), but does not reach the control plane. Open that UDP port at the control plane, allow outgoing UDP to it at the host, and check that the address does not go through Cloudflare's proxy |
| `the control plane refused the WireGuard key` | The token has expired or belongs to another host. Choose **Get a new token** in the console and run the command again |
| `The control plane has not connected yet` | The control plane cannot reach the host. Check the address and port in the console, and open TCP port 9443 in every firewall in front of the host, also the one of your hosting provider |
| `the token has expired` | Choose **Get a new token** in the console and run the command again |
| `the agent does not run` | Its last messages are below the error. `sudo journalctl -u craftmatrix-agent` shows more |

### Later

| Problem | Fix |
| --- | --- |
| A host is offline | On the host: `systemctl status craftmatrix-agent`. Behind a firewall, also `sudo journalctl -u craftmatrix-net`, and check UDP port 51821 at the control plane. Otherwise: From the control plane's machine, `nc -zv <host> 9443` shows whether the port is open. Servers keep running while the host is offline |
| A server does not start | Open its last job in the console. It shows the step that failed and the last log lines |
| Players cannot join | Open the port of the proxy, 25565 by default, at your router or hosting provider |
| A console does not list a Bedrock server | See [Find a Bedrock server from a console](#find-a-bedrock-server-from-a-console) |
| Only Bedrock players cannot join | Open their port, 19132 by default, for TCP and UDP. Check on the proxy's **Servers** page that the address is the public one of the host |

## What the installers change

### On the control plane

Everything runs in three containers, `caddy`, `api` and `db`. Their data is in the Docker volumes `craftmatrix_caddy`, `craftmatrix_data` and `craftmatrix_db`. The settings, with the database password, are in `deploy/.env`. Nothing else on the machine changes, apart from Docker if you let it be installed.

To do it by hand, copy `deploy/.env` from this example, choose a long random password and run `sudo docker compose --project-directory deploy up -d --build`:

```
CRAFTMATRIX_HOST=192.168.1.10
CRAFTMATRIX_CERTIFICATE=private
CRAFTMATRIX_PUBLIC_URL=https://192.168.1.10
CRAFTMATRIX_INSTALL_URL=http://192.168.1.10
CRAFTMATRIX_DATABASE_PASSWORD=
```

`CRAFTMATRIX_CERTIFICATE` is `public`, `private` or `files`. `CRAFTMATRIX_INSTALL_URL` is where hosts download the agent. With `public` or `files`, it is the same as the public URL.

### On a game host

| Change | By hand |
| --- | --- |
| Packages: `nftables`, `iproute2`, and Docker or Podman if missing. For Podman also `uidmap`, `slirp4netns`, `iptables`, `dbus-user-session`, `aardvark-dns` and `netavark` | `apt install` or `dnf install`. The installer then skips them |
| The user `craftmatrix`, without login. With Docker, its service has the group `docker` | `useradd --system --user-group --home-dir /var/lib/craftmatrix --shell /usr/sbin/nologin craftmatrix` |
| With Podman: 65536 user IDs and group IDs, a session without login, its Podman socket, and the right to set memory limits | `usermod --add-subuids ... --add-subgids ...`, `loginctl enable-linger craftmatrix`, `systemctl --user enable --now podman.socket`, and `Delegate=` for `user@<id>.service` |
| With Podman: the empty folder `/var/lib/cni`, so that Podman 4 can set up networks | `mkdir -p /var/lib/cni` |
| The program `/usr/local/bin/craftmatrix-agent` | It is in the file from [the console](#a-host-that-cannot-download-from-the-control-plane) |
| The services `craftmatrix-agent` and `craftmatrix-net`. The second has root rights. It handles the firewall rule and WireGuard, and installs updates of the agent that your control plane has signed | The files are in `/etc/systemd/system` |
| Settings in `/etc/craftmatrix`, data in `/var/lib/craftmatrix`, the WireGuard key in `/var/lib/craftmatrix-net` | |
| An nftables rule that blocks ports 25600 to 25699 from outside the private network | `sudo nft list table inet craftmatrix` shows it |
| Open ports in ufw or firewalld, if one is active: 9443 TCP, 7551 UDP, with WireGuard 51820 UDP, and with Podman 25565 to 25599 and 25600 to 25699 TCP, and 19132 to 19199 TCP and UDP for Bedrock players | `ufw allow 9443/tcp` or `firewall-cmd --permanent --add-port=9443/tcp` |

The installer adds no firewall rules at your hosting provider or router. Open the ports there yourself.
