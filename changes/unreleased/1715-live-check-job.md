---
section: Changed
user: Run now and Check now on the Policy pages work in the background: the page answers at once, shows how far the check is, and Cancel ends it
---
The check no longer depends on the browser: closing the tab or a reverse proxy's timeout does not cut it short, and a second click joins the check that is running. A finished check is listed in Activity with who started it, how long it took, how many devices were read or did not answer, and how many deviate (#1715, thanks @Noschvie)
