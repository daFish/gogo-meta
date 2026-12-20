# [2.0.0](https://github.com/daFish/gogo-meta/compare/v1.8.0...v2.0.0) (2026-05-30)


* refactor!: remove legacy .looprc support ([fc0102d](https://github.com/daFish/gogo-meta/commit/fc0102dca6f07b5529e8943e2d1298502c806310))


### BREAKING CHANGES

* `.looprc` is no longer read. A repository that relied on a
`.looprc` ignore list to exclude directories from `exec`/`run`/`git`/`npm` will
now run those commands against the previously-excluded directories. Replace it
with the `--exclude-only`/`--exclude-pattern` filters, or remove the entries
from the `projects` map in `.gogo`. `gogo validate` also no longer validates
`.looprc` files.

# [1.8.0](https://github.com/daFish/gogo-meta/compare/v1.7.0...v1.8.0) (2026-05-30)


### Features

* **migrate:** keep .gitignore in sync when moving repos ([f2522b7](https://github.com/daFish/gogo-meta/commit/f2522b77f6d99a54496dffb55e4756fa13b86112))
* **migrate:** reconcile the working copy with the configuration ([8e8c05f](https://github.com/daFish/gogo-meta/commit/8e8c05f09235dc7af2e01aefff1f701add8555ac))

# [1.7.0](https://github.com/daFish/gogo-meta/compare/v1.6.0...v1.7.0) (2026-05-30)


### Features

* **validate:** check configured projects exist in the working copy ([487786e](https://github.com/daFish/gogo-meta/commit/487786ec7e3608c7a27fd6914c3d0b113ad1a971))

# [1.6.0](https://github.com/daFish/gogo-meta/compare/v1.5.0...v1.6.0) (2026-03-06)


### Features

* add option to validate configuration files ([53353ea](https://github.com/daFish/gogo-meta/commit/53353ea0b4a02a73722442c782171af032386323))
* display a list of failed projects after git pull ([02394a0](https://github.com/daFish/gogo-meta/commit/02394a00e1a11274ad981fa827965f148f1dd1eb))

# [1.5.0](https://github.com/daFish/gogo-meta/compare/v1.4.0...v1.5.0) (2026-03-05)


### Bug Fixes

* **project:** pass empty overlay list on write to prevent absorption ([b637bf0](https://github.com/daFish/gogo-meta/commit/b637bf01a67fde0855e65894f918f458490e3cea))


### Features

* **cli:** add -f/--file global option for overlay configs ([02ef2ca](https://github.com/daFish/gogo-meta/commit/02ef2ca77e752a1b6df90896c04c6cafed05485d))
* **config:** add overlay config merging and multi-file support ([d1335c1](https://github.com/daFish/gogo-meta/commit/d1335c14e9d11a400a69e9b1fc1ecfc3a8ae53f3))

# [1.4.0](https://github.com/daFish/gogo-meta/compare/v1.3.0...v1.4.0) (2026-03-03)


### Features

* **config:** add YAML support for .gogo configuration files ([d298ebc](https://github.com/daFish/gogo-meta/commit/d298ebcfc0f958bf821cbe573483bc4b907f6411))
* **init:** add --format flag to choose JSON or YAML config ([c2117bb](https://github.com/daFish/gogo-meta/commit/c2117bba37bb1f4e2ba56d6d95362cc59e8bafe3))

# [1.3.0](https://github.com/daFish/gogo-meta/compare/v1.2.0...v1.3.0) (2026-02-12)


### Features

* build a container image if a new release was published ([eb055e1](https://github.com/daFish/gogo-meta/commit/eb055e1aa05638e97b0c1c90793f80f07faa233b))

# [1.2.0](https://github.com/daFish/gogo-meta/compare/v1.1.1...v1.2.0) (2026-02-12)


### Features

* add imported projects to gitignore ([e56f38e](https://github.com/daFish/gogo-meta/commit/e56f38e59064de59a6237d9904790e489fde7605))

## [4.0.0](https://github.com/daFish/gogo-meta/compare/v3.2.0...v4.0.0) (2026-12-20)


### ⚠ BREAKING CHANGES

* **cli:** gogo exec, gogo run, gogo update, gogo git status|pull|push|branch|checkout|update and gogo npm install|ci|run now run in parallel by default instead of one project at a time. Set `execution: {mode: sequential}` in .gogo or .gogo.local, or pass --sequential, to keep the previous behaviour. --concurrency below 1 is now an error instead of meaning the default.
* **config:** config files that loaded before may now be rejected: unknown keys at any level (including annotations such as `_comment`, JSON keys in another case such as `Projects`, and YAML anchor holders such as `x-defaults:`), repeated keys in JSON, YAML values of the wrong type (unquoted numbers or booleans where a string is expected, `yes`/`no` for booleans, fractional `concurrency`), and YAML documents whose aliases expand beyond yaml.v3's limits.

### Features

* **cli:** let project create and import write to an overlay ([e7e2055](https://github.com/daFish/gogo-meta/commit/e7e2055532bc7fc59b3e7076933a4204e1d55fae)), refs [#99](https://github.com/daFish/gogo-meta/issues/99)
* **cli:** run loop commands in parallel by default ([6b70fa6](https://github.com/daFish/gogo-meta/commit/6b70fa6601115721ffdb66d80482f0cc7f253b23))
* **cli:** show a progress spinner while gogo update works ([8a2a4e1](https://github.com/daFish/gogo-meta/commit/8a2a4e1f0f1e8d743d1cb06af6b092d2ae767075))
* **config:** validate config files against a JSON Schema ([72bc126](https://github.com/daFish/gogo-meta/commit/72bc126cb68e1a2a1bed4c7c1ba0f3ca15805052))


### Bug Fixes

* **cli:** harden canonical remote matching after security review ([5197e0a](https://github.com/daFish/gogo-meta/commit/5197e0a58913eb85075f0df1397489b6eeb6ddff))
* **cli:** match remote URLs canonically in migrate and update ([454f9a6](https://github.com/daFish/gogo-meta/commit/454f9a65ead7e91a3e2348605f00d555d2d764ca)), refs [#81](https://github.com/daFish/gogo-meta/issues/81)
* **deps:** migrate go.yaml.in/yaml from v3 to v4 ([1895a99](https://github.com/daFish/gogo-meta/commit/1895a99ec61c105d3c6e2fb029256b9179fe585a))
* **deps:** update module github.com/mattn/go-isatty to v0.0.24 ([20d23f6](https://github.com/daFish/gogo-meta/commit/20d23f6e32ea9b39da3fd895d0756e7e39019b0c))
* **deps:** update module go.yaml.in/yaml/v3 to v3.0.6 ([40b3573](https://github.com/daFish/gogo-meta/commit/40b35730880851be402fdc517a146e0e98b46d6b))
* **deps:** update module go.yaml.in/yaml/v3 to v4 ([8663c77](https://github.com/daFish/gogo-meta/commit/8663c77b1f391a300b22122adb3c1b85b1072b52))
* **deps:** update module golang.org/x/term to v0.48.0 ([4c78a44](https://github.com/daFish/gogo-meta/commit/4c78a44a7baf219d6ad474a5ec04a9431fba309b))
* **deps:** update module golang.org/x/term to v0.49.0 ([3779425](https://github.com/daFish/gogo-meta/commit/37794254479fdf7a37fedd9626d7a2d648b0b68e))


### Build System

* **deps:** require Go 1.26.10 for the net/url fix (GO-2026-6218) ([0f5230f](https://github.com/daFish/gogo-meta/commit/0f5230f1a9bc5e9128964ca4facfaf4aaae5c8f7))
* **deps:** switch to the maintained YAML fork go.yaml.in/yaml/v3 ([87e9a60](https://github.com/daFish/gogo-meta/commit/87e9a6007ad877f1300f86296502d223acda605d))

## [3.2.0](https://github.com/daFish/gogo-meta/compare/v3.1.1...v3.2.0) (2026-09-11)


### Features

* **cli:** add gogo update to converge the working copy in one run ([f713cc9](https://github.com/daFish/gogo-meta/commit/f713cc968dddc68ec04f1f93dadb8ffe3e6cf8d1))
* **gitstate:** add read-only git inspection and fast-forward plumbing ([94a5e16](https://github.com/daFish/gogo-meta/commit/94a5e16ff6a733d6d15df7dd6da9a6d65539e985))


### Bug Fixes

* **ci:** emit postflight_steps instead of the deprecated postflight stanza ([93f1224](https://github.com/daFish/gogo-meta/commit/93f12246d0f8d3f0d110cd5fcb725c7a3dd5749a))
* **cli:** honor --parallel and --concurrency in gogo git update ([6a7e849](https://github.com/daFish/gogo-meta/commit/6a7e84991758f26d7a2e951b9d532a32b7d51747))
* **cli:** point every missing-directory hint at gogo update ([628447f](https://github.com/daFish/gogo-meta/commit/628447fd726cf6ec7cb9c4558fde5fec336bd269))
* **cli:** reject positional arguments on gogo git update ([f82866a](https://github.com/daFish/gogo-meta/commit/f82866a9cb25628e8afd6001f4b8d39fc69ef7be))
* **cli:** return the real run's exit code from gogo migrate --dry-run ([0211631](https://github.com/daFish/gogo-meta/commit/0211631ba55dae00fd0b81636d1678a71b848a9d))
* **loop:** report configured projects whose directory is missing ([9bdd399](https://github.com/daFish/gogo-meta/commit/9bdd39946d1a47b1bc89c8893d589d1588233575))


### Code Refactoring

* **cli:** split gogo migrate into a plan and an apply step ([e38b28b](https://github.com/daFish/gogo-meta/commit/e38b28b15cf66174f630f247ceb8f0d78df4e87c))


### Documentation

* add the implementation design for gogo update ([9a88364](https://github.com/daFish/gogo-meta/commit/9a88364595bc2e9bcdf3f27220f2395d75fba395))
* document gogo update ([dc4eb7c](https://github.com/daFish/gogo-meta/commit/dc4eb7cec63b42c336927a3375c4f801b49466bb))
* record the Phase 1 outcome and settle the unborn-branch question ([c987f1d](https://github.com/daFish/gogo-meta/commit/c987f1dba52ebcc1e20fc83106ca536dcf96c5b8))

## [3.1.1](https://github.com/daFish/gogo-meta/compare/v3.1.0...v3.1.1) (2026-09-07)


### Bug Fixes

* **ci:** attach release artifacts before the release is published ([e5ef699](https://github.com/daFish/gogo-meta/commit/e5ef699a3d88059e65f5bcfc1246bc87b5a301d0))

## [3.1.0](https://github.com/daFish/gogo-meta/compare/v3.0.1...v3.1.0) (2026-09-07)


### Features

* add project groups and --group filter ([cc2cfcd](https://github.com/daFish/gogo-meta/commit/cc2cfcd11dae9a3f97d7b3d737f9b366156adf4d))
* **config:** auto-merge .gogo.local overlay in global mode ([1673c4c](https://github.com/daFish/gogo-meta/commit/1673c4ced423f3071222666e826f0e8c37bfba36))


### Bug Fixes

* **cli:** announce the merged overlays once when --group is used ([3c698cb](https://github.com/daFish/gogo-meta/commit/3c698cb0fa3e40f1d48a4bf49b4710fe9ae5f4d1))
* **config:** apply the config ownership guard to the auto-loaded .gogo.local ([ade34cd](https://github.com/daFish/gogo-meta/commit/ade34cdb28b6dbe050d670cfb1a247d5fc8fe588))
* **config:** refuse .gogo config owned by another user ([b57d55e](https://github.com/daFish/gogo-meta/commit/b57d55ee1a3382c439e33bb9aa3d00a012adb1a2)), closes [#59](https://github.com/daFish/gogo-meta/issues/59)
* **giturl:** validate git URLs before handing them to git ([68eecfa](https://github.com/daFish/gogo-meta/commit/68eecfa7d8a216f5544a9b10a79c25a05ce9d21a)), closes [#63](https://github.com/daFish/gogo-meta/issues/63)
* **npm:** prevent path escapes in `npm link --all` ([9e9b237](https://github.com/daFish/gogo-meta/commit/9e9b237cf2b74e4b1c088797fae41329eb13afad)), closes [#58](https://github.com/daFish/gogo-meta/issues/58)
* **output:** strip control characters from untrusted terminal text ([51d61c7](https://github.com/daFish/gogo-meta/commit/51d61c719e5a8872ae899618b9be35ad22904757)), closes [#65](https://github.com/daFish/gogo-meta/issues/65)
* **ssh:** stop auto-adding scanned host keys to known_hosts ([2d66c40](https://github.com/daFish/gogo-meta/commit/2d66c400b99e58a1aa730ac156c60b3bacd217cd)), closes [#60](https://github.com/daFish/gogo-meta/issues/60) [#64](https://github.com/daFish/gogo-meta/issues/64)
* **validate:** resolve group references against all discovered config files ([0133dc4](https://github.com/daFish/gogo-meta/commit/0133dc4bb830b0373d1c21d97fc49a3778b260c6))


### Code Refactoring

* address review feedback on project groups ([9b555ad](https://github.com/daFish/gogo-meta/commit/9b555ada0f5be1623c3492d904b6853851477470))


### Documentation

* **security:** document the trust model for gogo run/exec ([cfeed44](https://github.com/daFish/gogo-meta/commit/cfeed445001f0dff89807e5ed2b79922a24ed7c1)), closes [#61](https://github.com/daFish/gogo-meta/issues/61)

## [3.0.1](https://github.com/daFish/gogo-meta/compare/v3.0.0...v3.0.1) (2026-09-02)


### Bug Fixes

* **deps:** update module github.com/stretchr/testify to v1.12.1 ([e0d292b](https://github.com/daFish/gogo-meta/commit/e0d292b705473cd66d7bd4f585793febd17e7e36))


### Documentation

* add v3 upgrade guide ([2ca51da](https://github.com/daFish/gogo-meta/commit/2ca51dab4fb8b32b4c4021951fda16d9e6f4ee6e))
* link upgrade guide from README ([818f789](https://github.com/daFish/gogo-meta/commit/818f789195cb4af1164b928c150c39bd9855ff66))

## [3.0.0](https://github.com/daFish/gogo-meta/compare/v2.0.0...v3.0.0) (2026-07-03)


### ⚠ BREAKING CHANGES

* rewrite the tool in Go (until 6ae349af)

### Bug Fixes

* **ci:** match release-please tags to existing v-prefixed history ([e0b777f](https://github.com/daFish/gogo-meta/commit/e0b777fb084450ff6f189b2c67a94bcec3c14806))
* **deps:** update dependency commander to v15 ([e1ac724](https://github.com/daFish/gogo-meta/commit/e1ac7242c75b6316aca54a40990f76279522a88a))


### Code Refactoring

* clean up the rewrite (dead code, typed Loop, ssh DI, parallel fix) ([d7f0071](https://github.com/daFish/gogo-meta/commit/d7f00713df38043f707930642ab0aec5b68570a4))
* implement recent changes in Go (until 44344a19) ([a243633](https://github.com/daFish/gogo-meta/commit/a2436336651025f36040a3d94f7ba0e2e85d8d1e))
* rewrite the tool in Go (until 6ae349af) ([6a33235](https://github.com/daFish/gogo-meta/commit/6a33235f409e18035aba5258aad7d1a71fe80ee7))
* **security:** use shell-free built-ins and improve signal handling (diverges from TS version) ([4e9ebee](https://github.com/daFish/gogo-meta/commit/4e9ebeed1588a2067ba332e8fd40335053de0865))

## [1.1.1](https://github.com/daFish/gogo-meta/compare/v1.1.0...v1.1.1) (2026-01-27)


### Bug Fixes

* add SSH host key verification before cloning repositories ([3aba347](https://github.com/daFish/gogo-meta/commit/3aba3479ccad8ee2bce6f5a13c36117d3a110bb5)), closes [#12](https://github.com/daFish/gogo-meta/issues/12)

# [1.1.0](https://github.com/daFish/gogo-meta/compare/v1.0.0...v1.1.0) (2026-01-19)


### Features

* add option --no-clone when importing projects ([450ef99](https://github.com/daFish/gogo-meta/commit/450ef99a22b4d89ffcd8a3365e3ddff540950064))

# 1.0.0 (2026-01-12)


### Bug Fixes

* add helper function to fix build errors on different platforms ([2293228](https://github.com/daFish/gogo-meta/commit/22932284c8f509f9ea135eb4a0004c1f1724a7e3))
* **deps:** update dependency commander to v14 ([717ebd0](https://github.com/daFish/gogo-meta/commit/717ebd09e2aeb4c1ca4e170a6cc388e2bb59e29a))
* **deps:** update dependency zod to v4 ([f8541e7](https://github.com/daFish/gogo-meta/commit/f8541e73001f1860b65d0ede64186999d968ef3d))
* handle timeouts on linux platforms better ([670dbbb](https://github.com/daFish/gogo-meta/commit/670dbbbd394090cd97e2768ea8a778f199cd7b5d))


### Features

* add semantic release ([80d32dc](https://github.com/daFish/gogo-meta/commit/80d32dcfb03dcaf5d192fda8559ede56ef2328c0))
* add support for pre-defined commands ([a634273](https://github.com/daFish/gogo-meta/commit/a634273b296f29485a1ce4fefe710fdc995cc11f))
* initial commit ([f2dfb85](https://github.com/daFish/gogo-meta/commit/f2dfb859dbd1717cd3dfda316b156d3328a8d758))
