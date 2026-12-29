---
section: Fixed
user: The Home Assistant app starts next to the OpenThread Border Router.
---
Home Assistant app: the firmware server is mapped to host port 8092 instead of 8081 by default. The OpenThread Border Router app uses 8081, so TasmoFleet did not start on installations with Thread ("port 8081 is already in use") (#1800)
