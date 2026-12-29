---
section: Fixed
---
A device was sometimes reported as sharing its MQTT topic with another device, and went over HTTP for a while, although it was alone there. It had only answered a question over HTTP at the same moment, which Tasmota also publishes over MQTT (#1809)
