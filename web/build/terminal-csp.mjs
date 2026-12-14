import {readFile} from "node:fs/promises";

// Only the two reviewed xterm 5.5.0 DOM renderer stylesheet creation sites.
// Fail closed if the pinned source changes; no global DOM or CSP mutation.
function constructedStyle(doc) {
  if (!doc.defaultView?.CSSStyleSheet || !("adoptedStyleSheets" in doc))
    throw Error("Constructed terminal stylesheets unavailable");
  const sheet = new doc.defaultView.CSSStyleSheet();
  doc.adoptedStyleSheets = [...doc.adoptedStyleSheets, sheet];
  let removed = false;
  return {
    set textContent(value) { if (!removed) sheet.replaceSync(value); },
    remove() {
      if (removed) return;
      removed = true;
      doc.adoptedStyleSheets = doc.adoptedStyleSheets.filter(item => item !== sheet);
    }
  };
}

export function terminalCSP() {
  return {
    name: "allmy-terminal-csp",
    setup(build) {
      build.onLoad({filter: /[\\/]@xterm[\\/]xterm[\\/]lib[\\/]xterm\.js$/}, async ({path}) => {
        let source = await readFile(path, "utf8");
        for (const field of ["_dimensionsStyleElement", "_themeStyleElement"]) {
          const pattern = new RegExp("this\\." + field +
            "\\s*=\\s*this\\._document\\.createElement\\(([\"'])style\\1\\)\\s*[,;]\\s*this\\._screenElement\\.appendChild\\(this\\." +
            field + "\\)", "g");
          if ([...source.matchAll(pattern)].length !== 1)
            throw Error("Unreviewed xterm stylesheet creation: " + field);
          source = source.replace(pattern, () => "this." + field + "=__allmyConstructedTerminalStyle(this._document)");
        }
        return {contents: "const __allmyConstructedTerminalStyle = " + constructedStyle.toString() + ";\n" + source, loader: "js"};
      });
    },
  };
}
