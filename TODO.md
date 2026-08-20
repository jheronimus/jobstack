# TODO

Tasks and architectural roadmap for Jobstack.

## Polish UI so that the page reads completely as prose

Convert all remaining dashboard forms and settings accordions into seamless, flowing prose paragraphs. The entire dashboard should read as a cohesive morning executive brief and interactive Mad Libs configuration.

### Objectives
1. **Full Natural Language Settings**: Replace detached textboxes and checkboxes with inline editable tokens and sentence toggles (e.g., *"Я ищу роли [Head of Product, CPO] с зарплатой от [250 000 ₽] в формате [только удаленно]..."*).
2. **Reactive Scrubbers via Alpine.js**: Embed click-and-drag number scrubbers and cycling toggles that dynamically recalculate narrative metrics on the client in 0ms.
3. **Auto-Persist via HTMX**: Debounce and flush inline edits directly to the SQLite `settings` table on change/release (`@change` -> `hx-post="/settings/save"`).

### Design References & Inspirations
- **Bret Victor — Explorable Explanations / Tangle.js**: [worrydream.com/Tangle](http://worrydream.com/Tangle/)  
  *Pioneering framework for reactive prose documents with interactive numerical scrubbers.*
- **Luke Wroblewski — Natural Language Forms**: [lukew.com/ff/entry.asp?1007](https://www.lukew.com/ff/entry.asp?1007)  
  *Research and UI patterns demonstrating improved engagement through Mad-Libs sentence forms.*
- **37signals / Basecamp & HEY**: Conversational status narratives replacing traditional analytics dashboards.
- **FiveThirtyEight & NYT Upshot**: Dynamic narrative forecasting models that adapt prose based on user parameter sliders.
