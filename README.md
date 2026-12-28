# README

## About

This is the official Wails React-TS template.

You can configure the project by editing `wails.json`. More information about the project settings can be found
here: https://wails.io/docs/reference/project-config

## Emulator readers

Select a reader, then choose a fact provider for the game. FactFinder remembers the reader on this computer. It retries automatically if the emulator or device disconnects.

| Reader | Local connection | Setup |
| --- | --- | --- |
| RetroArch | UDP 55355 | Enable Network Commands and load a game with a core that exposes its memory. |
| NWA | TCP 48879 | Start the emulator's NWA server. The status shows the emulator name and version when available. |
| QUsb2Snes | WebSocket 23074 | Start QUsb2Snes and connect a device. FactFinder attaches to the first device listed and shows its name. |

Emulator watches display integers in hexadecimal. Use bank-relative addresses in the provider. FactFinder keeps banks separate, including WRAM and SRAM at the same offset.

## Read timing

Choose one top-level timing setting in `readplan.yml` for any emulator or process reader.

- `FPS: 60` targets one read every 16.667 ms. Fractional engine rates such as `FPS: 59.94` are supported.
- `ReadInterval: 8` keeps the existing fixed delay in whole milliseconds between read starts.

To use the game's engine rate, replace the `ReadInterval` line with `FPS`. For example, a provider can start with these lines.

```yaml
Name: Example
Platform: SNES
FPS: 59.94
Watches:
  - {name: level, address: "0x10", type: U8, bank: wram}
```

FactFinder uses the configured rate as a polling target. It does not detect or synchronize with actual game frames. If a read runs long, missed frames are skipped. Lua runs on every successful sample, and the State and Watches tables refresh up to 30 times per second. Partial reads are discarded and stale rows clear when the connection is lost.

## Linux process reader

Select **Linux/Proton/Wine** and a process provider. Each provider belongs in its own directory under `~/.config/FactFinder/Providers/` with `readplan.yml` and `factbuilder.lua`.

For Hammerwatch 1.32, use **Hammerwatch Any% (Proton)** with GE-Proton10-34 and its bundled 32-bit Wine Mono. Select the provider before starting a run. The menu should show zero players. Starting Castle Hammerwatch with a Paladin should show level 1, one player, 75 HP and 50 mana. The constructor signature and managed field offsets depend on the runtime and game version.

If Linux denies access to the game's memory, use FactFinder as a parent process. Set the game's Steam launch options to the following, replacing the executable path.

```text
"/absolute/path/to/FactFinder" --launch <any_current_options> %command%
```

Steam starts FactFinder and the game together. Select the reader and provider in that window. FactFinder exits when the launched command finishes. This mode requires no system permission changes.

### Process read plans

- Set `ProcessName` to the executable basename, such as `Hammerwatch.exe`. The default bank is `process`. Set `PointerSize` to 4 or 8 bytes when the guest architecture may differ from the Linux loader. The default follows the loader's ELF class.
- Without a signature, the base is the first mapping of the executable. A watch may set `module` to another mapped filename to use its base instead.
- A top-level `pattern` searches readable executable mappings, including anonymous JIT code. Use space-separated hex bytes and `??` for wildcards. The reader adds `offset` to the first match, reads a pointer there if `deref: true`, then adds `resultOffset`.
- A watch starts at the base plus `address`. Each entry in `offsets` adds a hex offset and dereferences a pointer, except the last, which only adds the offset. For example, `[0, 0x3C, 8, 0x10]` follows three pointers and reads the field at +0x10. A null link yields the type's zero value. A failed read discards the sample.
- `String` reads a Mono UTF-16 string. A positive `stringLength` selects a bounded NUL-terminated byte string. Both are capped at 512 units. Use `when: {menuName: GameHUD}` to read a field only when an earlier string watch matches. Otherwise the field gets its zero value.

### Hammerwatch inventory and level objects

Inventory watches use player slot 1 and its shared party data. Lua resolves shared, individual, infinite and disabled lives into `state.lives`. `state.currentPotion` names the held potion. Vendor coins are the shared collectibles that discount shop prices. `classUpgrades` lists active upgrade IDs.

For the current floor, `wallSwitches`, `floorSwitches` and `bossLockButtons` list object IDs and their states. Lua reports active and total counts for each group. The three numbered locks use the floor's seals and the indicators by the boss door. `state.bossDoorLocked` is a boolean when the door button or seals establish its status, and `"Unknown"` when the loaded objects are insufficient. Each numbered lock triggers one split per act when it changes from locked to unlocked on the same floor during a run. Already-open locks and duplicate door indicators do not trigger extra splits.

Two optional formats extend `String` watches for 32-bit Wine Mono. Both require `PointerSize: 4` and a pointer chain ending at the collection or tree object.

- `monoList: {stride: 0x20, field: 8}` reads a managed string reference at the given field offset in each inline element of a `List<T>`, up to 256 elements.
- `monoTree` specifies the branch, leaf and object class names and field offsets. Branches hold child arrays and leaves hold lists. The reader matches producer names against `objectNames` and returns comma-separated `id=state` pairs. It rebuilds the index when the root changes and once a second, sampling indexed object states every tick.

Run the optional Hammerwatch replay from the FactFinder repository with the providers repository alongside it.

```sh
HAMMERWATCH_PROVIDER="$PWD/../OpenSplit-FactFinderProviders/Hammerwatch/PC/Any% (Proton)" go test -race ./...
```

## Live Development

To run in live development mode, run `wails dev` in the project directory. This will run a Vite development
server that will provide very fast hot reload of your frontend changes. If you want to develop in a browser
and have access to your Go methods, there is also a dev server that runs on http://localhost:34115. Connect
to this in your browser, and you can call your Go code from devtools.

## Building

To build a redistributable, production mode package, use `wails build`.
