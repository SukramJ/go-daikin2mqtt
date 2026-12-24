# Provenance: where a fact and a file come from

go-daikin2mqtt states facts about systems it does not own: the ONECTA cloud,
the Faikin firmware and Home Assistant. They end up in the characteristic
catalog, in code comments and in these pages.

## Where a fact comes from

- **The ONECTA cloud.** Characteristics, their values and the paths of a PATCH
  are as the API description in the
  [Daikin Developer Portal](https://developer.cloud.daikineurope.com) gives
  them (it needs an account), and as devices answer:
  `daikin2mqtt-util points <id>` prints what the cloud reports, with `--mock`
  what the portal's mock endpoint answers.
- **The Faikin firmware.** Topics, keys and command values are the interface of
  [ESP32-Faikout](https://codeberg.org/RevK/ESP32-Faikout) and its library
  ESP32-RevK. A comment names the file and the function, and says so when a key
  depends on the firmware version.
- **MQTT topics** follow the
  [mqtt-smarthome 2.0 specification](https://github.com/mqtt-smarthome/mqtt-smarthome/blob/master/SPEC.md);
  a comment names its section.
- **Home Assistant.** The discovery schemas come from
  [go-ha-catalog](https://github.com/SukramJ/go-ha-catalog), the rendering from
  [go-hamqtt](https://github.com/SukramJ/go-hamqtt).

What cannot be checked against one of these is marked as not verified, or left
out.

## Where the files come from

1. The second line of a file's head names the project's authors, those of
   [`AUTHORS`](../AUTHORS). A file with a portion of another project names it on
   the same line, with holder and licence:

   ```text
   // SPDX-License-Identifier: MIT
   // Copyright (C) 2026 The go-daikin2mqtt Authors. Portions derived from <project>, Copyright <years> <holder>, <licence>.
   ```

   A portion is about five statements, members or table rows in the source's
   order that neither a protocol nor a required behaviour fixes; in doubt it is
   one.
2. A file, or a connected part of it, that follows a source file function by
   function says so in a comment of its own:
   `// Structure: parallel to <path> (<project>) — <reason>.`
3. Comments and pages are in this project's own words. Another project is
   described, not judged. A comment or a page says what holds and why, without
   the number of a working paper.

`script/headercheck` holds this with the tests: the heads, the notices in
[THIRD-PARTY-NOTICES.md](../THIRD-PARTY-NOTICES.md), the labels, and the lists
beside it (`works.tsv`, `unheaded.tsv`, `decided.tsv`, `labelled.tsv`). It holds
what a file says, not whether it says enough: a portion without a word of it is
found by comparing with the sources, which is a read.
