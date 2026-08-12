[ ] Add a primitive automatic backup mechanism for the DB
[ ] Add a log viewer tab to WebUI
[x] Remove hh_raise and hh_refresh entirely (browser automation risked flagging the HH account). HH cookies now come from a separate throwaway account used only for hh_collection.
[x] Replaced hh_collection Selenium fetching with curl_cffi browser-TLS impersonation — no browser, no cookies. Needs a soak period to confirm hh.ru doesn't rate-limit or flag anonymous fetching.