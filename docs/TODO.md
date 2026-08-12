[x] Make Headhunter fetch global (but not hourly for now)
[x] Polish the WebUI
[x] Refactor app.py to split responsibilities, it does too much currently
[ ] Add a primitive automatic backup mechanism for the DB
[ ] Add a log viewer tab to WebUI
[ ] Research ways to improve JSON generation reliability. Instructor still a bad idea?
[ ] Implement an URL extraction feature for TG posts that links to hh.ru/linkedi/etc
[x] Remove hh_raise and hh_refresh entirely (browser automation risked flagging the HH account). HH cookies now come from a separate throwaway account used only for hh_collection.
[ ] Revisit the hh_collection scraping approach: replace Selenium with the API-impersonation route (e.g. hh-applicant-tool) or a headless-HTTP client like curl_cffi, so no real browser is needed at all.