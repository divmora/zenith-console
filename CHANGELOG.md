# Changelog

## [0.4.0](https://github.com/divmora/zenith-console/compare/v0.3.0...v0.4.0) (2026-12-27)


### Features

* act on review comments on the console's own pull requests ([#62](https://github.com/divmora/zenith-console/issues/62)) ([94e60c1](https://github.com/divmora/zenith-console/commit/94e60c1a3bcb3242219493ce2e73d687394d163b))
* an environment for each repository ([#65](https://github.com/divmora/zenith-console/issues/65)) ([a6f0b3c](https://github.com/divmora/zenith-console/commit/a6f0b3c9269211c6668a87491af8b325bf0a06ac)), refs [#52](https://github.com/divmora/zenith-console/issues/52)
* API tokens for scripts and CI ([#67](https://github.com/divmora/zenith-console/issues/67)) ([a1af3d1](https://github.com/divmora/zenith-console/commit/a1af3d17ac21f4245bdf6d5a0ff0cf1eeadbcdf6)), refs [#53](https://github.com/divmora/zenith-console/issues/53)
* **executor:** limit sandboxes to an egress allowlist ([#59](https://github.com/divmora/zenith-console/issues/59)) ([54a0ae0](https://github.com/divmora/zenith-console/commit/54a0ae0e8dc97c3061f8f6dbb52430f8fd322416)), refs [#41](https://github.com/divmora/zenith-console/issues/41)
* **executor:** support tolerations for Kubernetes sandbox pods ([#58](https://github.com/divmora/zenith-console/issues/58)) ([7c8db8d](https://github.com/divmora/zenith-console/commit/7c8db8dbef087a0306d8318313d902b547c4e01e)), refs [#39](https://github.com/divmora/zenith-console/issues/39)
* findings list with scans, start work and dismiss ([#60](https://github.com/divmora/zenith-console/issues/60)) ([4f5909a](https://github.com/divmora/zenith-console/commit/4f5909a9d92d8e1f17ee02fee082011647d76551))
* notifications by email, Slack and signed webhooks ([#68](https://github.com/divmora/zenith-console/issues/68)) ([dacc128](https://github.com/divmora/zenith-console/commit/dacc128f3b5f98eb107d472bbbdc714f107297bc)), refs [#54](https://github.com/divmora/zenith-console/issues/54)
* scheduled scans that keep the findings list up to date ([#64](https://github.com/divmora/zenith-console/issues/64)) ([941bb99](https://github.com/divmora/zenith-console/commit/941bb992b63e7ed8cdfbde9dc312b1adf0e3cba7)), refs [#49](https://github.com/divmora/zenith-console/issues/49)
* show and set up zenith's review of the change, within the budget ([#66](https://github.com/divmora/zenith-console/issues/66)) ([69dc6c9](https://github.com/divmora/zenith-console/commit/69dc6c9eee6beb6d705b767c839707de70ebfdd9)), refs [#61](https://github.com/divmora/zenith-console/issues/61)
* **tasks:** fix failing CI on Zenith's own pull requests ([#63](https://github.com/divmora/zenith-console/issues/63)) ([c7c1b31](https://github.com/divmora/zenith-console/commit/c7c1b314c8df3010fe45cb398af4c353d42710d6))


### Bug Fixes

* **deploy:** allow HTTPS to public IPv6 addresses with restrictEgress ([#44](https://github.com/divmora/zenith-console/issues/44)) ([7219680](https://github.com/divmora/zenith-console/commit/7219680a94bc978972af0385f7e7ab71d821837a)), refs [#38](https://github.com/divmora/zenith-console/issues/38)
* **deps:** update zenith to 0.4.2 ([#57](https://github.com/divmora/zenith-console/issues/57)) ([b488b1d](https://github.com/divmora/zenith-console/commit/b488b1d97578190a78d6964afdf90be13c6f5d80))
* **metrics:** count a task's usage once when its plan is reviewed ([#70](https://github.com/divmora/zenith-console/issues/70)) ([4736e82](https://github.com/divmora/zenith-console/commit/4736e825f718456264ae3939f5947b2c1c08ebc0)), refs [#56](https://github.com/divmora/zenith-console/issues/56)
* **models:** charge cached tokens at the cached price ([#47](https://github.com/divmora/zenith-console/issues/47)) ([0ee280e](https://github.com/divmora/zenith-console/commit/0ee280e7b24476d7308ff8a2bf222204153a14cf))
* **tasks:** accept every saved model profile name ([#42](https://github.com/divmora/zenith-console/issues/42)) ([0cef640](https://github.com/divmora/zenith-console/commit/0cef640cb4ffa3d2cf37565f6b289923a7c0bf7f)), refs [#35](https://github.com/divmora/zenith-console/issues/35)
* **tasks:** clone only recent history into sandboxes ([#46](https://github.com/divmora/zenith-console/issues/46)) ([2bff47d](https://github.com/divmora/zenith-console/commit/2bff47dfd85530902bd2aa8d6fa8185a46295e10)), refs [#40](https://github.com/divmora/zenith-console/issues/40)
* **tasks:** give a resumed plan the keys of all its models ([#69](https://github.com/divmora/zenith-console/issues/69)) ([1574138](https://github.com/divmora/zenith-console/commit/157413847dd405713b1806594b280d347a080a75))
* **tasks:** use the sandbox proxy variables for the clone ([#45](https://github.com/divmora/zenith-console/issues/45)) ([5ef24ec](https://github.com/divmora/zenith-console/commit/5ef24ec3eb50f89a3b07027440c1f09f71df8bbf)), refs [#37](https://github.com/divmora/zenith-console/issues/37)

## [0.3.0](https://github.com/divmora/zenith-console/compare/v0.2.0...v0.3.0) (2026-12-25)


### Features

* **deploy:** Helm chart for Kubernetes installs ([#34](https://github.com/divmora/zenith-console/issues/34)) ([b01fac5](https://github.com/divmora/zenith-console/commit/b01fac54ad74bfb1774990e77e364a74f4eefe35))
* run tasks with zenith 0.4.0 ([#31](https://github.com/divmora/zenith-console/issues/31)) ([8fb07e8](https://github.com/divmora/zenith-console/commit/8fb07e83b84d1ce51e3493754d37d3a5bfbb0e84))

## [0.2.0](https://github.com/divmora/zenith-console/compare/v0.1.0...v0.2.0) (2026-12-22)


### Features

* **ui:** dashboard-style left sidebar instead of the top navbar ([#19](https://github.com/divmora/zenith-console/issues/19)) ([28de4cc](https://github.com/divmora/zenith-console/commit/28de4cc3da9d5e6f53cab359d9863161682c6ee2))


### Bug Fixes

* **docker:** install Debian security fixes in the image ([#30](https://github.com/divmora/zenith-console/issues/30)) ([cf82214](https://github.com/divmora/zenith-console/commit/cf8221443efec9ed0c20857fe238a907bc690cb6))

## 0.1.0 (2026-12-13)


### Features

* console scaffold with OIDC sign-in, licence keys and PostgreSQL (C0) ([#2](https://github.com/divmora/zenith-console/issues/2)) ([4625ed0](https://github.com/divmora/zenith-console/commit/4625ed06abb4788c59d07b4a690f6478637c916e))
* Kubernetes executor (C5b) ([#15](https://github.com/divmora/zenith-console/issues/15)) ([ce41a4f](https://github.com/divmora/zenith-console/commit/ce41a4f14026c34f1752c09900dcb38687eba873))
* model profiles, usage and daily token budgets (C4) ([#13](https://github.com/divmora/zenith-console/issues/13)) ([8da5997](https://github.com/divmora/zenith-console/commit/8da5997a9458f29b4af31381c08ee945a41046b1))
* plan review and opening pull requests (C2) ([#11](https://github.com/divmora/zenith-console/issues/11)) ([90fc77f](https://github.com/divmora/zenith-console/commit/90fc77fdc0073a22de5408050bf500ffe67347b7))
* Prometheus metrics and the Metrics page (C5c) ([#16](https://github.com/divmora/zenith-console/issues/16)) ([a1476ef](https://github.com/divmora/zenith-console/commit/a1476efd80fc284af2a48dba83a3b8668a9b1946))
* run tasks in Docker sandboxes with live events (C1 backend) ([#4](https://github.com/divmora/zenith-console/issues/4)) ([e6ae8cf](https://github.com/divmora/zenith-console/commit/e6ae8cf167905c1c9889397114a2c088cf991672))
* scheduled persona runs and the audit log page (C5a) ([#14](https://github.com/divmora/zenith-console/issues/14)) ([b3a5c11](https://github.com/divmora/zenith-console/commit/b3a5c111107b1c418c372ff66596016417249ef5))
* start tasks from issues through webhooks (C3) ([#12](https://github.com/divmora/zenith-console/issues/12)) ([40d4c45](https://github.com/divmora/zenith-console/commit/40d4c450f33c60b875db594746d56fc5ca06bf8b))
* web UI for tasks, repositories and the licence (C1) ([#5](https://github.com/divmora/zenith-console/issues/5)) ([9073cc0](https://github.com/divmora/zenith-console/commit/9073cc071999b8db0a09809bb7850b13cb051f99))


### Bug Fixes

* unlimited licence limits from the portal, plus the docs site ([#17](https://github.com/divmora/zenith-console/issues/17)) ([5536b3b](https://github.com/divmora/zenith-console/commit/5536b3bcd2ed27404e31ca1f038591802054a9d4))
