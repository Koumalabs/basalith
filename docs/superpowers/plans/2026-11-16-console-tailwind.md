# Console Tailwind : plan de mise en œuvre

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Objectif :** réécrire toute la console (`web/`) avec Tailwind CSS v4 et une bibliothèque de composants dans `web/src/ui/`, au look de la planche validée, puis supprimer `styles.css`.

**Architecture :** Tailwind v4 cohabite avec `styles.css` pendant la migration. On pose d'abord les jetons (`src/index.css`, `@theme`) et les composants `ui/`, puis chaque zone de pages passe aux composants et retire sa section de `styles.css`. La dernière tâche supprime la feuille et ses tests, remplacés par des garde-fous sur la source `.tsx`.

**Pile technique :** React 19, Vite 7, Tailwind CSS v4 (`@tailwindcss/vite`), `clsx` et `tailwind-merge`, `lucide-react`, Vitest, Testing Library.

**Spec :** `docs/superpowers/specs/2026-11-16-console-tailwind-design.md`. Référence visuelle : `docs/design/maquettes/systeme-design-v2.html`. Ses valeurs (couleurs, tailles, arrondis) font foi : l'ouvrir pour chaque composant.

## Contraintes globales

- Toutes les commandes `npm` se lancent dans `web/`. Chaque tâche finit avec `npm run lint && npm test && npm run build` au vert.
- Jetons (noms Tailwind → valeurs) : `bg-alt #161616`, `bg #1a1a1a`, `surface #1f1f1f`, `surface-2 #262626`, `surface-3 #2e2e2e`, `overlay #212121`, `line #262626`, `line-2 #313131`, `line-3 #424242`, `t1 #ededed`, `t2 #b4b4b4`, `t3 #8f8f8f`, `t4 #5e5e5e` (désactivé seulement), `brand #3ecf8e`, `brand-solid #006239`, `brand-solid-h #00744a`, `brand-edge #1a9a63`, `brand-soft rgba(62,207,142,.10)`, `brand-line rgba(62,207,142,.35)`, `warn #f5a524`, `warn-soft rgba(245,165,36,.10)`, `warn-line rgba(245,165,36,.35)`, `err #e5484d`, `err-text #ff8a8d`, `err-solid #b8262b`, `err-solid-h #cc3036`, `err-soft rgba(229,72,77,.10)`, `err-line rgba(229,72,77,.35)`, `pk #e5c07b`. Arrondis : `xs 4px`, `sm 6px`, `md 8px`, `lg 12px`. Ombres : `pop` = `0 8px 24px rgba(0,0,0,.45),0 1px 3px rgba(0,0,0,.4)`, `dlg` = `0 24px 64px rgba(0,0,0,.6),0 4px 16px rgba(0,0,0,.4)`. Voile : `rgba(0,0,0,.6)`.
- Corps de texte à 13 px. Contrôles `sm 26px`, `md 30px`, `lg 36px`. Libellés : monospace, 11 px, capitales, interlettrage `.12em`, couleur `t2` ou `t3`.
- **Jamais de trait de couleur sur un élément actif** (barre, listes, onglets, menus, cartes de choix, radios) : l'actif se lit à `bg-surface-3` et `text-t1`. Seuls l'anneau `focus-visible` (`outline-2 outline-brand outline-offset-2`) et l'état « Copié » (`border-brand-line text-brand`) portent du vert.
- Aucune couleur arbitraire (`-[#…]`, `rgb(`, `hsl(`) dans un `.tsx`, sauf la coloration syntaxique. Aucun attribut `style` : la CSP de production est `style-src 'self'`.
- Cases cochées et radios en blanc (`t1`), pas en vert. Interrupteur allumé : `bg-brand-solid border-brand-edge`.
- Dépendances ajoutées : `tailwindcss`, `@tailwindcss/vite`, `clsx`, `tailwind-merge`, aux versions exactes (le `package.json` épingle tout). Rien d'autre.
- Tests de comportement : on peut changer **comment** un test trouve un élément (rôle, nom accessible, `data-*`). On ne change pas **ce qu'il vérifie**. Si un test vérifiait une classe porteuse de sens (`copied`, `on`, `active`), il vérifie l'attribut qui la remplace (`data-state="copied"`, `aria-pressed`, `aria-current`).
- Pages hors planche : leur disposition actuelle est conservée et reçoit les nouveaux composants. La coque, l'accueil d'une base et l'explorateur suivent la disposition de la planche.
- Textes de l'interface en français, inchangés sauf là où la planche en change (titres de groupe masqués à l'écran).

## Points de vigilance de la relecture

1. **Préflight Tailwind pendant la cohabitation** : le reset de Tailwind (marges, `button`, `h1`) change les pages non encore migrées. On l'accepte pendant la branche, mais `styles.css` doit être importé **après** `index.css` pour garder la priorité. Test : tâche 1, ordre des imports dans `main.tsx`.
2. **`aria-disabled` sur un bouton** : pas de survol ni d'appui, et le clic ne déclenche rien. Test : tâche 2.
3. **Menus et palette au clavier après la réécriture** (flèches, Échap, Tab, retour du focus) : les tests existants de `CommandPalette`, `Menu` et `BaseSwitcher` doivent passer sans changer leurs assertions. Tâches 5 et 6.
4. **Fenêtres natives `<dialog>`** : `showModal` absent sous jsdom, voile par `::backdrop` (`backdrop:bg-black/60`). Le composant `Dialog` garde le garde-fou `typeof d.showModal === "function"`. Test : tâche 5.
5. **Écran étroit (< 720 px)** : Connect et Recherche en icônes seules, nom du sélecteur de base caché à l'œil mais lu par les lecteurs d'écran (`sr-only` sous `max-[720px]`, jamais `hidden`). Test : tâche 6.

---

### Task 1: Tailwind, jetons et `cn()`

**Fichiers :**
- Modifier : `web/package.json`, `web/package-lock.json`, `web/vite.config.ts`, `web/src/main.tsx`
- Créer : `web/src/index.css`, `web/src/ui/cn.ts`, `web/src/ui/tokens.test.ts`

**Interfaces :**
- Produit : `cn(...inputs: ClassValue[]): string` (clsx puis twMerge, avec les tailles de texte et les ombres personnalisées déclarées dans `extendTailwindMerge` pour que `text-t2` et `text-xs` ne s'écrasent pas). Classes Tailwind de tous les jetons ci-dessus (`bg-surface-2`, `text-t3`, `border-line-2`, `rounded-md`, `shadow-pop`, `font-mono`…).

- [ ] **Étape 1 : tests qui échouent** dans `ui/tokens.test.ts` (même lecture du disque que l'actuel `styles.test.tsx`) :
  - `"surfaces ordonnées"` : dans `index.css`, la luminance de `--color-bg-alt` < `--color-bg` < `--color-surface` < `--color-surface-2` < `--color-surface-3`, et `--color-line` < `--color-line-2` < `--color-line-3`.
  - `"t3 lisible"` : contraste `t3` sur `bg-alt` ≥ 4,5 (calcul WCAG dans le test).
  - `"mouvement réduit"` : `index.css` contient `prefers-reduced-motion: reduce` avec `transition: none` et `animation: none`.
  - `"ordre des feuilles"` : dans `main.tsx`, `import "./index.css"` précède `import "./styles.css"`.
  - `"cn fusionne"` : `cn("text-t2", "text-t1") === "text-t1"`, `cn("text-xs", "text-t2")` garde les deux.
- [ ] **Étape 2 :** `npx vitest run src/ui/tokens.test.ts` → FAIL (fichiers absents).
- [ ] **Étape 3 :** installer `tailwindcss`, `@tailwindcss/vite`, `clsx`, `tailwind-merge` (`npm i -E`), ajouter `tailwindcss()` aux `plugins` de `vite.config.ts`, écrire `index.css` : `@import "tailwindcss";`, `@theme` avec les jetons (le namespace `--color-*` reçoit d'abord `initial` pour retirer la palette par défaut, `--font-sans`, `--font-mono`, `--radius-*`, `--shadow-pop`, `--shadow-dlg`), une couche `@layer base` (`body` : `bg-bg text-t1 text-[13px]/[1.5] font-sans antialiased`, `color-scheme: dark`, `:focus-visible` vert), et le bloc mouvement réduit. Écrire `ui/cn.ts`.
- [ ] **Étape 4 :** `npm test && npm run build` → PASS. Les tests de `styles.test.tsx` restent verts (la feuille n'a pas bougé).
- [ ] **Étape 5 : commit** `feat(console): Tailwind v4, jetons du système de design et cn()`

### Task 2: boutons

**Fichiers :**
- Créer : `web/src/ui/Button.tsx`, `web/src/ui/Button.test.tsx`, `web/src/ui/guards.ts`, `web/src/ui/guards.test.ts`

**Interfaces :**
- Produit :
  - `type ButtonVariant = "primary" | "secondary" | "ghost" | "danger" | "danger-solid" | "link"`, `type Size = "sm" | "md" | "lg"`.
  - `buttonClass(o?: { variant?: ButtonVariant; size?: Size; icon?: boolean; pressed?: boolean; copied?: boolean; full?: boolean; className?: string }): string`, exportée pour les `<Link>` et `<a>` qui ont l'air de boutons.
  - `<Button variant size icon loading pressed copied full …ButtonHTMLAttributes>`. `loading` affiche `<Spinner/>`, pose `aria-busy` et désactive. `pressed` pose `aria-pressed`. `copied` pose `data-state="copied"`. `type="button"` par défaut.
  - `<ButtonGroup>` (bouton scindé : arrondis internes à 0, `-ml-px`), `<Segmented options={{value,label}[]} value onChange aria-label>` (boutons `aria-pressed`).
  - `<Spinner size?: 14 | 16>` (`animate-spin`, `aria-hidden`).
  - `guards.ts` : `ACTIVE_STROKE: RegExp`, qui reconnaît une classe de trait coloré (`border|ring|outline|shadow|decoration|divide`-`(brand|warn|err)…`) ; `strokeOffenders(classes: string): string[]`.
  - Chaque composant `ui/` qui a un état actif exporte sa table de classes d'état sous le nom `ACTIVE_CLASSES` (chaîne), que le garde-fou relit.

- [ ] **Étape 1 : tests qui échouent**
  - `guards.test.ts` / `"repère un trait de couleur"` : `strokeOffenders("bg-surface-3 border-brand ring-2 ring-warn/40 text-t1 focus-visible:outline-brand")` → `["border-brand","ring-warn/40"]` (le `focus-visible:` est permis).
  - `Button.test.tsx` :
    - `"rôles"` : pour chaque variante, `buttonClass({variant})` contient une classe `hover:`, une `active:` et une `disabled:`.
    - `"aria-disabled coupe survol, appui et clic"` : `<Button aria-disabled="true" onClick={fn}>` ; le clic n'appelle pas `fn` ; les classes `hover:` et `active:` sont préfixées par `enabled:` ou portent `aria-disabled:` qui les neutralise (vérifier `buttonClass()` contient `aria-disabled:pointer-events-none`).
    - `"danger plein désactivé lisible"` : `buttonClass({variant:"danger-solid"})` contient `disabled:opacity-100` et `disabled:text-err-text`.
    - `"pressed sans trait de couleur"` : `strokeOffenders(ACTIVE_CLASSES)` → `[]`.
    - `"copied"` : `<Button copied>` a `data-state="copied"` et la classe `text-brand`.
    - `"loading"` : `aria-busy="true"`, `disabled`.
- [ ] **Étape 2 :** `npx vitest run src/ui` → FAIL.
- [ ] **Étape 3 :** implémenter à partir de la section « Boutons » de la planche (rôles, tailles 26/30/36, icône carrée, `kbd` en `font-mono text-[11px] text-t3`, le principal en `bg-brand-solid border-brand-edge text-white`).
- [ ] **Étape 4 :** `npx vitest run src/ui` → PASS.
- [ ] **Étape 5 : commit** `feat(ui): boutons, groupe, contrôle segmenté et garde-fou des traits`

### Task 3: champs et choix

**Fichiers :**
- Créer : `web/src/ui/Field.tsx`, `web/src/ui/Input.tsx`, `web/src/ui/Choice.tsx`, et leurs `.test.tsx`

**Interfaces :**
- Produit :
  - `<Field label hint? error? htmlFor? children>` : `label` au-dessus (`text-t2`), aide en `text-xs text-t3`, erreur en `text-err-text` avec une icône `AlertTriangle` et `role="alert"`. Le libellé est relié au champ par `htmlFor` ou par `useId`, passé à l'enfant via un contexte `FieldContext` (`{ id, describedBy, invalid }`).
  - `inputClass(o?: { size?: Size; invalid?: boolean; className?: string }): string`, pour les `<input>` et `<select>` natifs déjà en place (`Filters`, `RowPanel`).
  - `<Input size? prefix? suffix? invalid? …InputHTMLAttributes>` : le cadre est le conteneur (`focus-within:border-brand-line focus-within:ring-3 focus-within:ring-brand-soft`), l'`<input>` interne reçoit `ref` (`forwardRef`), avec `aria-invalid` et `aria-describedby` tirés du contexte.
  - `<Textarea>` (monospace 12,5 px), `<Select prefix? …SelectHTMLAttributes>` (`<select>` natif habillé, chevron `ChevronDown` en surimpression, préfixe discret comme « schéma »), `<PasswordInput>` (bouton œil `aria-label` « Afficher » / « Masquer »).
  - `<Checkbox checked indeterminate? onChange label?>` (`<input type="checkbox">` natif, `appearance-none`, coché en `bg-t1`, `indeterminate` posé par `ref`), `<Radio>`, `<ChoiceCard name value checked onChange title description>` (radio natif dans un `<label>`, actif `bg-surface-3 border-line-3`), `<Switch checked onChange label>` (`role="switch"`, `aria-checked`). `Choice.tsx` exporte `ACTIVE_CLASSES` (union des classes cochées et actives).

- [ ] **Étape 1 : tests qui échouent**
  - `"Field relie libellé, aide et erreur"` : `getByLabelText("Nom")` trouve l'input ; avec `error`, l'input a `aria-invalid="true"` et `aria-describedby` pointe vers le texte d'erreur.
  - `"Select garde la valeur"` : `userEvent.selectOptions` change la valeur et appelle `onChange`.
  - `"PasswordInput bascule"` : le clic sur « Afficher » passe `type` à `text` et le nom du bouton à « Masquer ».
  - `"Checkbox partielle"` : `indeterminate` met `el.indeterminate === true`.
  - `"Switch au clavier"` : Espace inverse `aria-checked`.
  - `"choix sans trait de couleur"` : `strokeOffenders(ACTIVE_CLASSES)` → `[]`, et `ACTIVE_CLASSES` ne contient pas `bg-brand` sauf le `Switch` (`aria-checked:bg-brand-solid`).
- [ ] **Étape 2 :** `npx vitest run src/ui` → FAIL.
- [ ] **Étape 3 :** implémenter d'après la planche, sections « Champs » et « Cases, radios, interrupteurs ».
- [ ] **Étape 4 :** `npx vitest run src/ui` → PASS.
- [ ] **Étape 5 : commit** `feat(ui): champs, sélecteur, cases, radios, cartes de choix et interrupteur`

### Task 4: badges, surfaces, retours, données

**Fichiers :**
- Créer : `web/src/ui/Badge.tsx`, `web/src/ui/Surface.tsx`, `web/src/ui/Feedback.tsx`, `web/src/ui/Data.tsx`, `web/src/ui/Label.tsx`, et `ui/surfaces.test.tsx`

**Interfaces :**
- Produit :
  - `Badge.tsx` : `<Tag tone?: "neutral" | "new" | "prod" round?>`, `<Pill tone: "ok" | "warn" | "err" | "mute">` (point `<i>` sauf `mute`), `<Dot tone: "ok" | "warn" | "err" | "off" label?>` (avec `label`, `role="img"` et `aria-label`), `<Count>`, `<Kbd>`.
  - `Label.tsx` : `<Label as?: "span" | "h3" | "th" | "dt" dim?>`, libellé en capitales monospace. Avec `as="th"`, il reste une cellule de tableau (régression déjà testée dans `styles.test.tsx`).
  - `Surface.tsx` : `<Card interactive? tone?: "default" | "danger">`, `<CardHeader title actions?>`, `<CardBody>`, `<CardFooter>` (fond `bg-alt`, actions à droite), `<IconTile icon tone?: "neutral" | "brand" | "err" size?: "sm" | "md">`, `<Fact icon label value tone?>`, `<Empty icon? title description? actions? dotted?>` (bord `border-dashed border-line-3`, `dotted` ajoute le fond pointillé par `bg-[radial-gradient(...)]` construit sur `var(--color-line-2)`, sans couleur en dur), `<DangerZone title description action>`.
  - `Feedback.tsx` : `<Callout tone: "info" | "warn" | "err" | "ok" title? actions? role?>` (fond doux, sans bord pour warn, err et ok), `<Toast>`, `<Skeleton className>`, `<PageError>` (`role="alert"`).
  - `Data.tsx` : `<Table>` avec `thead` en libellés monospace, et `numeric` sur `<Th>` et `<Td>` qui aligne à droite en chiffres tabulaires. Aussi `<KeyValue rows: {k: ReactNode; v: ReactNode; action?: ReactNode}[]>`, `<ProgressBar value max tone?>` (`role="progressbar"`, `aria-valuenow`), `<CodeBlock code lang? header? copy?>` (bouton `CopyButton` en haut à droite).

- [ ] **Étape 1 : tests qui échouent** (`ui/surfaces.test.tsx`) :
  - `"Label en th reste une cellule"` : jsdom ne compile pas Tailwind, donc on vérifie les classes. `<Label as="th">` ne porte pas `block`, et `<Label>` (span) porte `block`.
  - `"Pill exige un ton"` : chaque ton a une classe de fond `bg-*-soft` ou `bg-surface-2`.
  - `"Dot étiqueté"` : `getByRole("img", {name: "en panne"})`.
  - `"ProgressBar"` : `aria-valuenow="82"`, `aria-valuemax="100"`.
  - `"Callout warn sans bord"` : ses classes ne contiennent pas `border-warn`.
- [ ] **Étape 2 :** `npx vitest run src/ui` → FAIL.
- [ ] **Étape 3 :** implémenter d'après la planche, sections « Badges », « Cartes et surfaces », « Messages », « Tableaux ».
- [ ] **Étape 4 :** `npx vitest run src/ui` → PASS.
- [ ] **Étape 5 : commit** `feat(ui): badges, cartes, états vides, messages et données`

### Task 5: superpositions et navigation

**Fichiers :**
- Créer : `web/src/ui/Menu.tsx`, `web/src/ui/Dialog.tsx`, `web/src/ui/Sheet.tsx`, `web/src/ui/Tooltip.tsx`, `web/src/ui/Tabs.tsx`, `web/src/ui/Steps.tsx`, `web/src/ui/Pagination.tsx`, `web/src/ui/index.ts`, et `ui/overlays.test.tsx`
- Modifier : `web/src/pages/explorer/Menu.tsx` (devient une façade qui réexporte `ui/Menu`, gardée tant que des pages l'importent)

**Interfaces :**
- Consomme : `Button`, `buttonClass`, `cn`.
- Produit :
  - `ui/Menu.tsx` : `<Menu label triggerClassName? trigger: ReactNode items: MenuEntry[] align?: "start" | "end" disabled? title?>`, avec `type MenuEntry = { label: string; onSelect: () => void; icon?: LucideIcon; disabled?: boolean; danger?: boolean; shortcut?: { text: string; aria: string } } | { separator: true } | { heading: string }`. Il reprend tel quel le comportement de `pages/explorer/Menu.tsx` (focus sur le premier élément, flèches, Échap, Tab, clic à l'extérieur, retour du focus). Exporte aussi `menuPanelClass` et `menuItemClass(o: {danger?, current?})` pour `BaseSwitcher`, `ColumnMenu` et la palette. `ACTIVE_CLASSES` = classes de `current`.
  - `<Dialog open onClose title description? icon? tone?: "default" | "danger" footer children labelledBy?>` sur `<dialog>` natif (`showModal` si disponible, `backdrop:bg-black/60`, `cancel` → `onClose`). `DialogFooter` = `CardFooter` au rayon `lg`.
  - `<Sheet open onClose title meta? footer children side?: "right">` : panneau à droite de 440 px, voile, Échap ferme, focus piégé comme dans l'actuel `ConnectPanel` (reprendre son code de piège au focus).
  - `<Tooltip label>` : `title` natif plus un nom accessible. Pas de composant flottant.
  - `Tabs.tsx` : `<Tabs aria-label items: {id, label, count?}[] value onChange>` (`role="tablist"`, flèches gauche et droite, actif en `aria-selected:bg-surface-3`), `<FileTab active preview pinned icon label onSelect onClose? closeLabel>` et `<FileTabs>` (barre `bg-alt`, onglet actif `bg-bg text-t1`, `italic` en aperçu). `ACTIVE_CLASSES` couvre les deux.
  - `<Steps steps: string[] current: number>` (`<ol>`, `aria-current="step"`), `<Pagination page pages onPage pageSize? onPageSize? total?>`.
  - `ui/index.ts` réexporte tous les composants.

- [ ] **Étape 1 : tests qui échouent** (`ui/overlays.test.tsx`) :
  - `"menu au clavier"` : ouvrir, la flèche bas passe au 2ᵉ élément, Échap ferme et rend le focus au bouton. Les entrées `disabled` sont sautées.
  - `"dialog sans showModal"` : sous jsdom, `<Dialog open>` s'affiche sans lever d'erreur ; l'évènement `cancel` appelle `onClose`.
  - `"sheet Échap"` : Échap appelle `onClose`.
  - `"onglets au clavier"` : la flèche droite sélectionne l'onglet suivant.
  - `"navigation sans trait de couleur"` : `strokeOffenders` de `ACTIVE_CLASSES` de `Menu`, `Tabs` → `[]`.
  - `pages/explorer/Menu` : les tests existants de `ColumnMenu`, `Tables`, `DataGrid` qui ouvrent un menu restent verts sans changer leurs assertions.
- [ ] **Étape 2 :** `npx vitest run src/ui` → FAIL.
- [ ] **Étape 3 :** implémenter d'après la planche, sections « Menus », « Fenêtres », « Onglets ».
- [ ] **Étape 4 :** `npm test` → PASS.
- [ ] **Étape 5 : commit** `feat(ui): menu, fenêtre, panneau latéral, onglets, étapes, pagination`

### Task 6: coque

**Fichiers :**
- Modifier : `web/src/layout/Shell.tsx`, `Sidebar.tsx`, `BaseSwitcher.tsx`, `UpdateBanner.tsx`, `CommandPalette.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer les sections `Coque…` et `Palette`, ainsi que les règles `.upd-banner*` de la section `Mises à jour`)
- Modifier : `web/src/styles.test.tsx` (retirer les tests des sections supprimées : barre latérale, en-tête étroit, `.upd-banner`). Leurs assertions sont reprises ci-dessous dans les tests des composants.

**Interfaces :**
- Consomme : `Button`, `Menu`, `menuItemClass`, `Tag`, `Dot`, `Callout`, `Kbd`, `cn`.
- Produit : rien de nouveau pour les autres tâches. `Shell` garde ses props et ses routes.

- [ ] **Étape 1 : tests adaptés puis nouveaux**
  - Dans `Sidebar.test.tsx`, `Shell.test.tsx`, `CommandPalette.test.tsx`, `UpdateBanner.test.tsx` : remplacer les recherches par classe (`.side-link.active`, `.top-btn-text`…) par des rôles (`getByRole("link", {name, current: "page"})`) ou par `data-*`. Les assertions restent les mêmes.
  - `Sidebar.test.tsx` / `"groupes nommés"` : chaque groupe est un `<ul aria-label="Surveiller">` (etc.) sans titre visible ; `queryByText("Surveiller")` → null, `getByRole("list", {name: "Surveiller"})` existe.
  - `Sidebar.test.tsx` / `"actif sans trait de couleur"` : `strokeOffenders(Sidebar ACTIVE_CLASSES)` → `[]`, et ces classes ne contiennent ni `border-` ni `ring-` ni `shadow-` ni `before:`.
  - `Shell.test.tsx` / `"en-tête étroit"` : les textes « Connect » et « Rechercher » sont dans des `span` qui portent `max-[720px]:sr-only` ; le nom du sélecteur de base porte `max-[720px]:sr-only` et `truncate`, jamais `hidden`.
  - `Shell.test.tsx` / `"fil d'Ariane"` : sur `/p/boutique`, un lien vers `/serveur` puis le sélecteur de base portant le nom « boutique ».
  - `UpdateBanner.test.tsx` / `"bandeau sans trait"` : les classes du bandeau ne contiennent ni `border-` (sauf `border-0`) ni `shadow-`. En `warn` : `bg-warn-soft text-warn`. En `info` : `bg-overlay text-t1`.
- [ ] **Étape 2 :** `npx vitest run src/layout` → FAIL.
- [ ] **Étape 3 :** réécrire selon la planche, section « Coque » : en-tête de 44 px `bg-bg-alt border-b border-line` (logo, `/`, lien serveur, `/`, sélecteur de base avec `Tag prod` et les flèches `ChevronsUpDown`, bouton Connect `sm`, recherche `⌘K` à droite, compte). Barre de 200 px (50 px repliée) avec les entrées `h-8 rounded-sm text-t2`, `hover:bg-surface-2`, active `bg-surface-3 text-t1`, groupes séparés par `border-t border-line`, et Replier en pied. La clé `localStorage` est inchangée. Palette selon la planche (560 px, `shadow-dlg`, pied d'aide au clavier).
- [ ] **Étape 4 :** `npm test && npm run build` → PASS. Capture headless de `/` et `/p/<base>` (voir la tâche 13 pour la commande), comparée à la section « Coque » de la planche.
- [ ] **Étape 5 : commit** `feat(console): coque au système de design (en-tête, barre, palette, bandeau)`

### Task 7: connexion, projets, nouvelle base, page d'un projet, suppression

**Fichiers :**
- Modifier : `web/src/pages/Login.tsx`, `Projects.tsx`, `Project.tsx`, `NewDatabase.tsx`, `DeleteDialog.tsx`, `Placeholder.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer `Connexion`, `Projets`, `Nouvelle base et Connect` (sauf les règles `.cx-*`, qui partent à la tâche 11), `Page d'un projet et suppression`, `Nouvelle base : page en trois étapes`, `Suppression`)

**Interfaces :**
- Consomme : `Button`, `buttonClass`, `Field`, `Input`, `ChoiceCard`, `Checkbox`, `Card*`, `Empty`, `Pill`, `Steps`, `Dialog`, `PageError`, `CopyButton`.

- [ ] **Étape 1 :** adapter les recherches par classe dans les tests de ces pages (`Projects.test.tsx`, `Project.test.tsx`, `NewDatabase.test.tsx`, `DeleteDialog.test.tsx`, `Login.test.tsx`) aux rôles et aux noms. `DeleteDialog.test.tsx` : le bouton de suppression désactivé garde le nom « Tapez « <nom> » » (ou le libellé actuel), et le test de copie vérifie `data-state="copied"`.
- [ ] **Étape 2 :** `npx vitest run src/pages/*.test.tsx` → FAIL là où le balisage change.
- [ ] **Étape 3 :** réécrire en gardant la disposition actuelle. Les cartes de projet suivent la planche (« Cartes cliquables » : `IconTile sm`, nom, taille en mono, `Pill`, carte « Nouvelle base » en `Empty`). La fenêtre de suppression suit la planche (« Supprimer `boutique` ? »).
- [ ] **Étape 4 :** `npm test && npm run build` → PASS.
- [ ] **Étape 5 : commit** `feat(console): connexion, projets, création et suppression au système de design`

### Task 8: accueil d'une base et graphiques

**Fichiers :**
- Modifier : `web/src/pages/base/BasePage.tsx`, `NowCard.tsx`, `ServicesRow.tsx`, `ActivityCharts.tsx`, `ToHealth.tsx`, `CopyButton.tsx`, `web/src/charts/LineChart.tsx`, `Sparkline.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer `Accueil d'une base…`)

**Interfaces :**
- Consomme : `Fact`, `IconTile`, `Card*`, `Label`, `Segmented`, `ButtonGroup`, `Empty`, `Pill`.
- Produit : `CopyButton` garde sa signature (`{ text, icon?, label? }`), pose `data-state="copied"` en cas de réussite et passe par `Button copied`.

- [ ] **Étape 1 :** adapter `NowCard.test.tsx`, `CopyButton.test.tsx`, `useCopy.test.tsx`, `LineChart.test.tsx`, `Sparkline.test.tsx`. Là où ils lisent la classe `copied`, ils lisent `data-state="copied"`.
- [ ] **Étape 2 :** `npx vitest run src/pages/base src/charts` → FAIL.
- [ ] **Étape 3 :** disposition de la planche (« Écran assemblé ») : titre de 26 px, adresse en mono avec un bouton Copier, grille de 2×2 `Fact` (état, taille, sauvegarde, connexions), ligne des totaux avec un `Segmented` de période si la page en a un aujourd'hui, et trois cartes de mesure. Les courbes passent en `stroke` sur `var(--color-t2)` (variable CSS, pas de couleur en dur), les axes en `t3`.
- [ ] **Étape 4 :** `npm test && npm run build` → PASS.
- [ ] **Étape 5 : commit** `feat(console): accueil d'une base au système de design`

### Task 9: explorateur (cadre, liste, onglets, barre d'outils, filtres, panneau de ligne, structure, index)

**Fichiers :**
- Modifier : `web/src/pages/explorer/Tables.tsx`, `TableList.tsx`, `Toolbar.tsx`, `Filters.tsx`, `ColumnMenu.tsx`, `SelectionBar.tsx`, `RowPanel.tsx`, `Structure.tsx`, `Indexes.tsx`, `CopySql.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer `Explorateur` et `Explorateur : structure et index`)

**Interfaces :**
- Consomme : `FileTabs`, `FileTab`, `Select`, `Input`, `Button`, `Menu`, `Sheet`, `Field`, `Segmented`, `Empty`, `Table`, `Tag`.

- [ ] **Étape 1 :** adapter `Tables.test.tsx`, `Filters.test.tsx`, `RowPanel.test.tsx`, `Structure.test.tsx`, `Indexes.test.tsx` aux rôles. Nouveau test dans `Tables.test.tsx`, `"pas de Nouvelle table"` : `queryByRole("button", {name: /nouvelle table/i})` → null.
- [ ] **Étape 2 :** `npx vitest run src/pages/explorer` → FAIL.
- [ ] **Étape 3 :** disposition de la planche (« Coque », panneau secondaire et onglets) : panneau de 250 px `bg-bg-alt` (titre « Tables », `Select` schéma, recherche et bouton filtre, liste des tables avec l'icône `Table2`, active en `bg-surface-3`, bouton `⋮` au survol), puis la barre d'onglets `FileTabs`. Les données, la structure et les index passent par un `Segmented` dans le pied de la grille, comme sur la planche, si l'explorateur actuel les présente en onglets. `RowPanel` passe sur `Sheet`.
- [ ] **Étape 4 :** `npm test && npm run build` → PASS.
- [ ] **Étape 5 : commit** `feat(console): explorateur au système de design`

### Task 10: grille de données et éditeur SQL

**Fichiers :**
- Modifier : `web/src/pages/explorer/DataGrid.tsx`, `Cell.tsx`, `Results.tsx`, `SqlEditor.tsx`, et leurs tests
- Modifier : `web/src/index.css` (thème CodeMirror et jetons `--syn-*` déplacés depuis `styles.css`, dans `@layer components`)
- Modifier : `web/src/styles.css` (supprimer `Grille de données` et `Éditeur SQL`)

**Interfaces :**
- Consomme : `Checkbox`, `Pagination`, `Tabs`, `Callout`, `Button`, `Select`, `Kbd`.

- [ ] **Étape 1 :** adapter `DataGrid.test.tsx`, `Results.test.tsx`, `SqlEditor.test.tsx`. Les états de cellule s'expriment par `data-state="editing" | "dirty"` et `aria-selected` sur la ligne. Les tests qui lisaient `.xediting`, `.xpending` ou `.xsel` lisent ces attributs.
- [ ] **Étape 2 :** `npx vitest run src/pages/explorer` → FAIL.
- [ ] **Étape 3 :** suivre la planche (« Grille de données ») : en-têtes de 34 px `bg-bg-alt` (nom en 500, type en mono `t3`, clé `KeyRound` en `text-pk`), cellules de 32 px en mono 12 px, `NULL` en `t4`, ligne choisie `bg-surface-2`, cellule en édition `ring-1 ring-inset ring-line-3`, cellule modifiée `bg-warn-soft`, barre de sélection `bg-surface-2`, pied avec la pagination. Les largeurs de colonnes restent calculées comme aujourd'hui (`widths.ts`), sans attribut `style`. L'éditeur SQL suit la planche (« Éditeur SQL »), avec l'erreur en `Callout err` et les onglets de résultats en `Tabs`.
- [ ] **Étape 4 :** `npm test && npm run build` → PASS. Vérifier que le chunk paresseux de `SqlEditor` existe toujours dans `dist/assets`.
- [ ] **Étape 5 : commit** `feat(console): grille et éditeur SQL au système de design`

### Task 11: santé, sauvegardes, état du serveur, Connect

**Fichiers :**
- Modifier : `web/src/pages/base/Health.tsx`, `Backups.tsx`, `web/src/pages/health/*.tsx`, `web/src/pages/status/Status.tsx`, `web/src/connect/ConnectPanel.tsx`, `Code.tsx`, `parts.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer `Santé`, `État du serveur`, `Panneau Connect…` et les règles `.cx-*` restantes)

**Interfaces :**
- Consomme : `Card*`, `Table`, `Pill`, `Dot`, `Label`, `ProgressBar`, `Callout`, `CodeBlock`, `KeyValue`, `Sheet`, `Segmented`, `Tabs`, `Empty`.

- [ ] **Étape 1 :** adapter `Health.test.tsx`, `Backups.test.tsx`, `Verdict.test.tsx`, `Status.test.tsx`, `ConnectPanel.test.tsx`, `Code.test.tsx`, `parts.test.tsx` aux rôles et aux `data-*`. La coloration de `Code` (`tok-*`, `u-*`) garde ses classes, déplacées dans `index.css` avec les autres couleurs de syntaxe.
- [ ] **Étape 2 :** `npx vitest run src/pages/base src/pages/health src/pages/status src/connect` → FAIL.
- [ ] **Étape 3 :** garder la disposition actuelle avec les nouveaux composants. Connect passe sur `Sheet` (la largeur et le contenu de la planche « Panneau latéral » ne changent pas sa structure en étapes).
- [ ] **Étape 4 :** `npm test && npm run build` → PASS.
- [ ] **Étape 5 : commit** `feat(console): santé, sauvegardes, état du serveur et Connect au système de design`

### Task 12: comptes, réglages, pages du serveur

**Fichiers :**
- Modifier : `web/src/pages/base/Accounts.tsx`, `AccountPanel.tsx`, `Settings.tsx`, `web/src/pages/server/*.tsx`, et leurs tests
- Modifier : `web/src/styles.css` (supprimer `Serveur`, `Comptes`, `Mises à jour`, `Alertes`)
- Modifier : `web/src/styles.test.tsx` (retirer les tests `.acc-*`, `.upd-*`, `.alr-*` et `page Services`. Ils sont réécrits ci-dessous)

**Interfaces :**
- Consomme : `ChoiceCard`, `Checkbox`, `Switch`, `Field`, `Input`, `PasswordInput`, `Card*`, `DangerZone`, `Dialog`, `Callout`, `Table`, `Pill`, `CodeBlock`, `Fact`.

- [ ] **Étape 1 : tests réécrits**
  - `Accounts.test.tsx` / `"choix sans trait de couleur"` : déjà couvert par `Choice.tsx` ; vérifier ici que le rôle choisi a `aria-checked` ou `checked`, et que la grille des droits utilise `Checkbox` (`getAllByRole("checkbox")`).
  - `UpdatesPage.test.tsx` et `UpdatesCard.test.tsx` / `"mises à jour sans trait"` : les lignes et la section n'ont aucune classe `border-` (sauf `border-0`), `shadow-`, `ring-` ni `outline-` en dehors de `focus-visible:`.
  - `AlertsPage.test.tsx` / `"interrupteur et résultat"` : l'interrupteur est un `Switch` (`role="switch"`) ; le résultat d'un essai est un `Callout` `ok` ou `err` (classes `bg-brand-soft` ou `bg-err-soft`), sans bord.
  - `ServicesPage.test.tsx` / `"une ligne occupe toute la carte"` : chaque `li` de la liste des services ne porte ni `grid` ni `shadow-` ni `mt-` (reprend la régression du 2026-11-16).
  - Adapter les autres recherches par classe aux rôles.
- [ ] **Étape 2 :** `npx vitest run src/pages/base src/pages/server` → FAIL.
- [ ] **Étape 3 :** garder la disposition actuelle avec les nouveaux composants (cartes de choix pour les rôles, grille de cases pour les droits, `Switch` pour les alertes, `CodeBlock` pour les commandes).
- [ ] **Étape 4 :** `npm test && npm run build` → PASS.
- [ ] **Étape 5 : commit** `feat(console): comptes, réglages et serveur au système de design`

### Task 13: suppression de `styles.css`, garde-fous finaux, contrôle visuel

**Fichiers :**
- Supprimer : `web/src/styles.css`, `web/src/styles.test.tsx`
- Modifier : `web/src/main.tsx` (retirer l'import)
- Créer : `web/src/ui/source.test.ts`

- [ ] **Étape 1 : tests qui échouent** (`ui/source.test.ts`, lecture de tous les `src/**/*.tsx` hors tests) :
  - `"aucune couleur en dur"` : aucun fichier ne contient `-\[#`, `rgb(`, `rgba(`, `hsl(` ni `#[0-9a-f]{3,8}` dans une chaîne de classes, sauf `index.css`.
  - `"aucun style en ligne"` : aucun `style={` dans un `.tsx`.
  - `"plus d'anciennes classes"` : aucun `className` ne contient `btn`, `pill`, `tile`, `lab`, `side-`, `x[a-z]`-préfixés de l'ancien explorateur, `cx-`, `acc-`, `alr-`, `upd-`, `srv-`, `nb-`, `del-` (liste extraite de l'ancien `styles.css` au début de la tâche et collée dans le test).
  - `"plus de styles.css"` : le fichier n'existe pas.
- [ ] **Étape 2 :** `npx vitest run src/ui/source.test.ts` → FAIL (feuille et classes restantes).
- [ ] **Étape 3 :** supprimer la feuille et l'import, puis corriger chaque classe restante signalée par le test.
- [ ] **Étape 4 :** `npm run lint && npm test && npm run build`, puis à la racine `go build ./... && go test ./internal/console/...` → tout PASS.
- [ ] **Étape 5 : contrôle visuel.** Lancer la console de développement (`npm run dev`, avec une console Go sur `127.0.0.1:7400` si elle est disponible, sinon sur des réponses d'API simulées) et capturer chaque route à 1 440 px et à 700 px avec `chrome-headless-shell` de Playwright (`~/Library/Caches/ms-playwright/chromium_headless_shell-*/…`). Comparer à la planche. Corriger les écarts. Sur la page d'accueil d'une base, compter les requêtes `/api/v1` pendant 20 s : il faut le même nombre qu'avant la migration (mesurer `main` d'abord).
- [ ] **Étape 6 : commit** `refactor(console): retire styles.css, garde-fous sur la source`
