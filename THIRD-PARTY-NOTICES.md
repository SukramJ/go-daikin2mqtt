# Third-party notices

go-daikin2mqtt is licensed under the MIT License (see [`LICENSE`](LICENSE)).
Files with portions of another project name it in their copyright line;
[docs/provenance.md](docs/provenance.md) states the rules.

The binaries link the modules `go.mod` lists, each under its own licence:

| Module | Licence |
| --- | --- |
| [go-bridgeui](https://github.com/SukramJ/go-bridgeui), [go-ha-catalog](https://github.com/SukramJ/go-ha-catalog), [go-hamqtt](https://github.com/SukramJ/go-hamqtt), [go-mqtt](https://github.com/SukramJ/go-mqtt), of the same owner | MIT; their notices are in their repositories |
| `golang.org/x/sync` | BSD-3-Clause |
| `gopkg.in/yaml.v3` | MIT and Apache-2.0 |

## Works with portions in this tree

No file names a portion of another project.

## Acknowledgments

The Home Assistant integration
[Daikin Onecta](https://github.com/jwillemsen/daikin_onecta) by Johnny Willemsen
and contributors (GPL-3.0) speaks to the same cloud and inspired this project.
The local mode speaks the MQTT interface of the
[Faikin / Faikout firmware](https://codeberg.org/RevK/ESP32-Faikout) by RevK,
which runs on its own module.
