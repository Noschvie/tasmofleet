# TasmoFleet

TasmoFleet manages your Tasmota devices: configuration backups with restore, a settings policy with
a compliance view, safe firmware updates (single devices or in bulk) and fleet-wide commands.

**Status: experimental.** TasmoFleet opens from the Home Assistant sidebar and signs in with your Home Assistant
user and takes the MQTT broker from Home Assistant.

## Install

Add the repository `https://github.com/hellwand/ha-apps` in the app store of Home Assistant (menu at the top right,
**Repositories**), then open **TasmoFleet** in the store and install it. Home Assistant offers new versions as an update.

## Open the web interface

1. Start the app and switch on **Show in sidebar** on its page (Home Assistant leaves it off after an install). Then
   TasmoFleet appears in the **sidebar**; click it. Switch on **Watchdog** there as well, so that Home Assistant
   restarts the app if it stops answering.
2. Only **Home Assistant administrators** get in, and each one is a TasmoFleet administrator. Other Home Assistant
   users do not see the sidebar entry, and a request that reaches the app anyway gets a page that says only
   administrators can open TasmoFleet. There is no TasmoFleet password for this way in and no sign-in page.
3. This needs **Home Assistant Supervisor 2026.10.4 or later**. An older Supervisor does not strip the user
   headers a browser sends, so the app cannot tell an administrator from somebody who claims to be one.
   TasmoFleet asks the Supervisor for its version and, behind an older one, shows only a page that says to
   update it.

Home Assistant administrators can view the Users page of TasmoFleet but not change accounts there: their
accounts belong to Home Assistant. Local TasmoFleet accounts (see the direct port below) are managed on that page by the
TasmoFleet administrators who signed in locally.

## Ports

| Container port | Default host port | Use                                                                            |
| -------------- | ----------------- | ------------------------------------------------------------------------------ |
| `80/tcp`       | `8092`            | Firmware server your Tasmota devices download updates from (plain HTTP).       |
| `8080/tcp`     | off               | Optional direct web interface (HTTPS, self-signed certificate, local sign-in). |

Change the host port on the app's **Network** tab if it is taken. The firmware server is the reason for the
port: Tasmota cannot fetch updates over HTTPS.

### The direct port (optional)

The sidebar is the way in. If you also want to reach TasmoFleet without Home Assistant, from a browser on your
network or from a script:

1. On the app's **Network** tab enter a host port (for example `8080`) for `8080/tcp` and save, then restart the app.
2. Open the app's **Log** and use the one-time setup link of the first local administrator `admin`; it is printed on
   every start until a password is set. The log shows a path such as `/setup/account?token=...`. Open
   `https://<your Home Assistant host>:<host port>` followed by that path. The certificate is self-signed, so the
   browser warns once. The option `initial_admin_password` helps only if you set it before the app's first start.
3. This way in has TasmoFleet's **own accounts**; Home Assistant users get no access through it.

With the port off, the listener still runs inside the container: it is reachable on Home Assistant's internal
network (other apps can connect to it), just not on the host's network. It is protected by its own sign-in.

## First setup in TasmoFleet

Settings live in TasmoFleet's own database (System settings page), not in this app's configuration.

The first page suggests what Home Assistant knows; nothing applies until you finish it.

- **MQTT broker**: **Home Assistant** is chosen when the Mosquitto broker app is installed. TasmoFleet asks Home
  Assistant for the address, the user and the password and stores none of them; a new password there is picked up within a
  minute. **Other broker** is for a broker outside Home Assistant, **No MQTT** reaches the devices over HTTP only. Your
  devices keep their own MQTT login: TasmoFleet never sends them its own.
- **Device networks**: the address ranges your Tasmota devices live in. Nothing is contacted until you set them. The
  suggestion is the network Home Assistant itself is in: add the others, for example a separate IoT network.
- **Firmware base URL**: the address the devices use to reach the firmware server, for example
  `http://192.168.1.10:8092` (the Home Assistant host and the host port above, not `localhost`).
  The firmware server starts after the next restart of the app.

> [!CAUTION]
> **Without an ACL on the broker, every MQTT client can read the commands, passwords and device backups TasmoFleet
> sends through it.** Read the
> [broker ACL guide](https://github.com/hellwand/tasmofleet/blob/main/docs/mqtt-broker-acl.md) before you choose a
> broker. The Mosquitto app of Home Assistant does not enforce an `acl_file` in its version 7.1.3, so with it the
> guide's rules do nothing yet.

## What is still manual

- Networks that Home Assistant is not in itself are entered by hand (see First setup above).
- An installation from before 0.67.0 keeps its settings. To switch it to the Home Assistant broker, choose **Home
  Assistant** on the System settings page, tab MQTT.

## Configuration

| Option                   | Use                                                                                                                        |
| ------------------------ | -------------------------------------------------------------------------------------------------------------------------- |
| `initial_admin_password` | Optional. Password of the first local administrator on a fresh install, for the direct port; changed at the first sign-in. |

The option is only used on the first start and only matters for the direct port. **After your first sign-in, clear the option**: it stays in
this app's configuration and therefore in every Home Assistant backup of the app. Everything else is set in
TasmoFleet itself. The full variable reference is in
[docs/configuration.md](https://github.com/hellwand/tasmofleet/blob/main/docs/configuration.md#home-assistant-app).

## Data and backups

All data (database, encryption key, firmware cache, device backups) is in the app's private `/data`
and is part of every Home Assistant backup. TasmoFleet keeps running while the backup is made: it writes a
consistent copy of its database for the backup first and removes it afterwards, so a firmware update that runs at
that moment goes on. After a restore the first start uses that copy.

Restoring a backup restores the encryption key with the database, so stored device passwords keep
working.

## Security

The app comes with its own AppArmor profile: it can run only its own programs and write only to its own data folder. A
`decode-config` of your own in that folder is allowed too
([guide](https://github.com/hellwand/tasmofleet/blob/main/docs/installation.md#your-own-backup-decoder)).

## Raspberry Pi (aarch64)

The app runs on aarch64, the backup decoder (decoded JSON view and comparison of backups) included.

## Support

Issues and questions: <https://github.com/hellwand/tasmofleet/issues>.
