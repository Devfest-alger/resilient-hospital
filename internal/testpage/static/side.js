"use strict";
// Each hospital's own page, side by side. Each frame talks only to its own
// hospital, so its switch works without crossing sites.
fetch("side.json").then((r) => r.json()).then((pages) => {
  const box = document.getElementById("frames");
  for (const url of pages || []) {
    const f = document.createElement("iframe");
    f.src = url + "/";
    f.title = url;
    box.append(f);
  }
});
