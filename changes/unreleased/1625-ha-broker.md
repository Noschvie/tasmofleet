---
section: Added
user: The Home Assistant app takes the MQTT broker from Home Assistant.
---
With the Mosquitto broker app installed, the setup chooses it and nothing is typed; TasmoFleet asks Home Assistant for the login on its own, follows a changed password and stores neither. Existing installations keep their broker: choose **Home Assistant** under System, Settings, MQTT to switch (#1625, #209)
