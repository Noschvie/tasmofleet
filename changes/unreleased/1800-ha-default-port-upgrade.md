---
section: Upgrade notes: action may be required
user: Home Assistant app only: the default port of the firmware server is now 8092, so check your firmware base URL.
---
If you never changed the port on the app's Network tab, the update moves the firmware server from host port 8081 to 8092. Replace `:8081` with `:8092` in the firmware base URL (System, Settings, Advanced) and restart the app, or enter 8081 for `80/tcp` on the Network tab to keep the old port. A port you set yourself stays. Docker and Unraid installations are not affected (#1800)
