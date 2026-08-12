[ ] Add a primitive automatic backup mechanism for the DB
[ ] Add a log viewer tab to WebUI
[x] Remove hh_raise and hh_refresh entirely (browser automation risked flagging the HH account). hh_collection now fetches public pages anonymously with curl_cffi, so HH cookies, /hh_auth, and the headless-Firefox auth module were removed too.
[x] Replaced hh_collection Selenium fetching with curl_cffi browser-TLS impersonation — no browser, no cookies. Needs a soak period to confirm hh.ru doesn't rate-limit or flag anonymous fetching.