# Logos and visuals

Everything is produced by `generate.py` (the command is at the top of the
script) from the pebble in `docs/design/logo/` and the Inter font (SIL OFL),
converted to paths: no SVG depends on an installed font. Do not edit the files
by hand: change the script and run it again.

| File | Use |
|---|---|
| `logo/galet-fond-clair.svg` / `.png` | the pebble alone, on a light background |
| `logo/galet-fond-sombre.svg` / `.png` | the pebble alone, on a dark background |
| `logo/basalith-fond-clair.svg` / `.png` | pebble and name on one line, light background (transparent background) |
| `logo/basalith-fond-sombre.svg` / `.png` | pebble and name on one line, dark background (transparent background) |
| `readme/banniere-clair.svg` / `banniere-sombre.svg` | README header (GitHub picks one based on the theme); PNG at 2560 px for other uses |
| `site/og-image.png` | preview of shared links, 1200 × 630 |
| `site/favicon.svg` | tab icon, which follows the browser's light or dark theme |
| `site/favicon.ico` | tab icon for older browsers (16, 32, 48 px) |
| `site/apple-touch-icon.png` | iOS home screen, 180 px |
| `site/icon-192.png`, `site/icon-512.png` | web manifest (Android, PWA) |

For the website, in `<head>`:

```html
<link rel="icon" href="/favicon.ico" sizes="48x48">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<link rel="apple-touch-icon" href="/apple-touch-icon.png">
<meta property="og:image" content="https://basalith.example/og-image.png">
<meta property="og:image:width" content="1200">
<meta property="og:image:height" content="630">
<meta name="twitter:card" content="summary_large_image">
```

Colors (console tokens, `web/src/styles.css`): dark background
`#0e0e10`, text `#f2f2f3`, secondary `#b4b4ba`, muted `#8e8e96`.
