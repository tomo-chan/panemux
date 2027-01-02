# Changelog

## [1.0.0](https://github.com/tomo-chan/panemux/compare/v0.32.1...v1.0.0) (2027-01-02)


### ⚠ BREAKING CHANGES

* remove the Agent Board panel, its REST routes, the Command Center and the Board MCP server ([#615](https://github.com/tomo-chan/panemux/issues/615))

### Features

* add diagnostics endpoint and panemux diag ([#681](https://github.com/tomo-chan/panemux/issues/681)) ([e0c4d78](https://github.com/tomo-chan/panemux/commit/e0c4d78b62abb815964b4b2f7c78515517f2c1f9))
* add full Devin CLI support ([#625](https://github.com/tomo-chan/panemux/issues/625)) ([dea9a10](https://github.com/tomo-chan/panemux/commit/dea9a1073a051a7c1825d49fec3da94b8847128b))
* add per-host traffic to diagnostics ([#682](https://github.com/tomo-chan/panemux/issues/682)) ([817a188](https://github.com/tomo-chan/panemux/commit/817a188d676e66505d8b3f2066d395207056575c))
* an Attention queue of waiting tasks above the task board ([#604](https://github.com/tomo-chan/panemux/issues/604)) ([42c9e09](https://github.com/tomo-chan/panemux/commit/42c9e090994e556c0cc11dfb2aef061b5018ece5))
* bind a task to a pane only when exactly one pane shows it ([#623](https://github.com/tomo-chan/panemux/issues/623)) ([87fa218](https://github.com/tomo-chan/panemux/commit/87fa218bcd0d9318700959c145334ab5847bb245))
* collect agy tasks ([#653](https://github.com/tomo-chan/panemux/issues/653)) ([395ab74](https://github.com/tomo-chan/panemux/commit/395ab7436324f7147d3d42c6130e169a0c035a24))
* launch and resume Antigravity CLI tasks ([#652](https://github.com/tomo-chan/panemux/issues/652)) ([7fb431d](https://github.com/tomo-chan/panemux/commit/7fb431d264a627266b4611f23f741741b507cb9b))
* one glyph, label and color for each agent state ([#602](https://github.com/tomo-chan/panemux/issues/602)) ([f233227](https://github.com/tomo-chan/panemux/commit/f233227c84f4cb5417f6131f195699ebd6fa4155))
* publish availability changes on the event stream ([#658](https://github.com/tomo-chan/panemux/issues/658)) ([03ed58f](https://github.com/tomo-chan/panemux/commit/03ed58f35cc221bec875e553e94260b403fb467d))
* register Antigravity CLI process detection ([#650](https://github.com/tomo-chan/panemux/issues/650)) ([d84fbfc](https://github.com/tomo-chan/panemux/commit/d84fbfc180b4b977ff23fb8894609ee5e731152f))
* replace the browser's periodic reads with event stream touches ([#603](https://github.com/tomo-chan/panemux/issues/603)) ([44b47d8](https://github.com/tomo-chan/panemux/commit/44b47d80b7db44bdf265ede28c9957d05f7c457b))
* require the instance token on every API and WebSocket ([#601](https://github.com/tomo-chan/panemux/issues/601)) ([cf40a73](https://github.com/tomo-chan/panemux/commit/cf40a730510c9ab3b23f4827feaba8ad6a7b0235))
* resolve Antigravity CLI pane working directories ([#651](https://github.com/tomo-chan/panemux/issues/651)) ([36e74ff](https://github.com/tomo-chan/panemux/commit/36e74ff78d426b27afa485be008ff8112197ee02))
* serve the event stream at /ws/events ([#656](https://github.com/tomo-chan/panemux/issues/656)) ([fe95af5](https://github.com/tomo-chan/panemux/commit/fe95af510f563bc0ba541c5c01d3a5063288ed59))
* summarize agy tasks ([#654](https://github.com/tomo-chan/panemux/issues/654)) ([61c2ea4](https://github.com/tomo-chan/panemux/commit/61c2ea404fed89605838faea36b182d3587c7dd8))


### Bug Fixes

* **board:** handle SSH endpoint replacement and manual agmsg install ([#671](https://github.com/tomo-chan/panemux/issues/671)) ([cb8f984](https://github.com/tomo-chan/panemux/commit/cb8f98474771fd76aa3e02a37e421e8961d78947))
* bump pinned agmsg to v1.10.0 ([#670](https://github.com/tomo-chan/panemux/issues/670)) ([bc98a1d](https://github.com/tomo-chan/panemux/commit/bc98a1d99f5493bfc9fb81e5dd5826e7a4a1d269))
* bump pinned agmsg to v1.10.1 ([#673](https://github.com/tomo-chan/panemux/issues/673)) ([de6fc04](https://github.com/tomo-chan/panemux/commit/de6fc04563f8ed6beb648573cbe4f676f118b838))
* bump pinned agmsg to v1.9.6 ([#655](https://github.com/tomo-chan/panemux/issues/655)) ([d43e46b](https://github.com/tomo-chan/panemux/commit/d43e46b72882c07c21ab4f401ffa79a056dad898))
* **session:** keep slow ssh_tmux panes live when a redraw misses its deadline ([#608](https://github.com/tomo-chan/panemux/issues/608)) ([10a96c5](https://github.com/tomo-chan/panemux/commit/10a96c502e1d7a17ef2e40f598c77d1371efd417))
* use executable paths for agent detection ([#637](https://github.com/tomo-chan/panemux/issues/637)) ([939b207](https://github.com/tomo-chan/panemux/commit/939b207282782ade81680d2d5498526d6528a42a))


### Code Refactoring

* remove the Agent Board panel, its REST routes, the Command Center and the Board MCP server ([#615](https://github.com/tomo-chan/panemux/issues/615)) ([7e54e2b](https://github.com/tomo-chan/panemux/commit/7e54e2b0bcdcd4608c7746bf601c0fb9e5b1c07c))

## [0.32.1](https://github.com/tomo-chan/panemux/compare/v0.32.0...v0.32.1) (2026-12-09)


### Continuous Integration

* **release:** tag draft releases at creation ([#598](https://github.com/tomo-chan/panemux/issues/598)) ([b93db9f](https://github.com/tomo-chan/panemux/commit/b93db9f0b8b6aca82c03d83d89335d5b86c535ad))

## [0.32.0](https://github.com/tomo-chan/panemux/compare/v0.31.0...v0.32.0) (2026-12-08)


### Features

* **ws,ui:** 端末バックプレッシャー・入力優先・背景ペイン配信制御 ([#592](https://github.com/tomo-chan/panemux/issues/592)) ([#593](https://github.com/tomo-chan/panemux/issues/593)) ([7e4ebea](https://github.com/tomo-chan/panemux/commit/7e4ebea4734f6a42ab228282ffe75fcd15ee3fd6))
* ホスト常駐Goエージェントとhosttools統合を導入 ([#594](https://github.com/tomo-chan/panemux/issues/594)) ([85e50fd](https://github.com/tomo-chan/panemux/commit/85e50fd8bbc09678022ec01599cf5b5ace0ee616))

## [0.31.0](https://github.com/tomo-chan/panemux/compare/v0.30.0...v0.31.0) (2026-12-05)


### Features

* **board:** expose host-qualified identities through API and MCP ([#544](https://github.com/tomo-chan/panemux/issues/544)) ([8f1ed97](https://github.com/tomo-chan/panemux/commit/8f1ed97536c73d0c594f2cd0b468a2c600bdeb4f))
* **board:** relay host-qualified agmsg identities without panes ([#540](https://github.com/tomo-chan/panemux/issues/540)) ([5a6f44d](https://github.com/tomo-chan/panemux/commit/5a6f44d80f7482c8904943802865b8caaad8861c))
* **board:** show host-qualified identities and send to them from the UI ([#566](https://github.com/tomo-chan/panemux/issues/566)) ([1d4da24](https://github.com/tomo-chan/panemux/commit/1d4da241214c5891f6a928b61145bfdaa45582af))
* 分割プレビューで作業ディレクトリ外ファイルおよび ~/ パスの解決に対応 ([#569](https://github.com/tomo-chan/panemux/issues/569)) ([d6f459f](https://github.com/tomo-chan/panemux/commit/d6f459f8e653eab85fc01a1a4fd7a772e1c58fb8))


### Bug Fixes

* **agmsg:** SSH 接続先でログインシェルの PATH を補完しインストール・更新を安定化 ([#537](https://github.com/tomo-chan/panemux/issues/537)) ([#579](https://github.com/tomo-chan/panemux/issues/579)) ([63b3fb2](https://github.com/tomo-chan/panemux/commit/63b3fb2a631bd1f13d1477e0e3583aea211d2c78))
* batch macOS lsof probes and isolate task collection tests ([#408](https://github.com/tomo-chan/panemux/issues/408)) ([#567](https://github.com/tomo-chan/panemux/issues/567)) ([d69a771](https://github.com/tomo-chan/panemux/commit/d69a7717110f0f2f460c7013d915014d2bbd02bd))
* bump pinned agmsg to v1.7.2 ([#535](https://github.com/tomo-chan/panemux/issues/535)) ([cb68e59](https://github.com/tomo-chan/panemux/commit/cb68e59afae332a9196021ca8bc68a812d08d619))
* bump pinned agmsg to v1.7.3 ([#545](https://github.com/tomo-chan/panemux/issues/545)) ([9e4f519](https://github.com/tomo-chan/panemux/commit/9e4f519801c2e916508901999e3ad689a8fe4ed6))
* bump pinned agmsg to v1.7.4 ([#546](https://github.com/tomo-chan/panemux/issues/546)) ([57a7083](https://github.com/tomo-chan/panemux/commit/57a7083c8bee7fc6ee688d1ed3529fd3d0355eb0))
* bump pinned agmsg to v1.8.0 ([#547](https://github.com/tomo-chan/panemux/issues/547)) ([b10c81d](https://github.com/tomo-chan/panemux/commit/b10c81d49c71f826cd1ca96ee1eaaca63c573d44))
* bump pinned agmsg to v1.8.1 ([#548](https://github.com/tomo-chan/panemux/issues/548)) ([d17ca65](https://github.com/tomo-chan/panemux/commit/d17ca65e74e91c0a21aaebae0bcb097b9f9cfa29))
* bump pinned agmsg to v1.8.2 ([#549](https://github.com/tomo-chan/panemux/issues/549)) ([b7e63cd](https://github.com/tomo-chan/panemux/commit/b7e63cd5fc5ed358ed6fae56e461c6603842470b))
* bump pinned agmsg to v1.9.0 ([#550](https://github.com/tomo-chan/panemux/issues/550)) ([1469033](https://github.com/tomo-chan/panemux/commit/1469033dff8742b4fb689b27c21080d7e1b5351d))
* bump pinned agmsg to v1.9.1 ([#551](https://github.com/tomo-chan/panemux/issues/551)) ([dda967b](https://github.com/tomo-chan/panemux/commit/dda967b2cafe008cc7200022f5d8c929ea9eb1ac))
* bump pinned agmsg to v1.9.2 ([#563](https://github.com/tomo-chan/panemux/issues/563)) ([b40bd1a](https://github.com/tomo-chan/panemux/commit/b40bd1a712d66d4ce6022710910821c052d7f4c3))
* bump pinned agmsg to v1.9.3 ([#577](https://github.com/tomo-chan/panemux/issues/577)) ([bec52ad](https://github.com/tomo-chan/panemux/commit/bec52ad46375359f7dce5c33cff16e1fbd5f37cc))
* bump pinned agmsg to v1.9.5 ([#578](https://github.com/tomo-chan/panemux/issues/578)) ([074b3b9](https://github.com/tomo-chan/panemux/commit/074b3b978b760756d41fb9db3474d070b19080ec))
* open the Git working-tree root from Open in VSCode ([#576](https://github.com/tomo-chan/panemux/issues/576)) ([49a88e1](https://github.com/tomo-chan/panemux/commit/49a88e1252dcdec6adead736fb8165497aed3737))
* **tasks:** rc が別シェルを exec / exit してハンドオーバーしない場合に検知・掃除してエラーを返す ([#449](https://github.com/tomo-chan/panemux/issues/449)) ([#580](https://github.com/tomo-chan/panemux/issues/580)) ([70df3d8](https://github.com/tomo-chan/panemux/commit/70df3d889d2a6b0d0a9ec3eb75d5b72911407b2b))

## [0.30.0](https://github.com/tomo-chan/panemux/compare/v0.29.0...v0.30.0) (2026-11-08)


### Features

* remove Agent Board PTY onboarding ([#511](https://github.com/tomo-chan/panemux/issues/511)) ([3da39f6](https://github.com/tomo-chan/panemux/commit/3da39f628832575ed71d6933e923363f437c3424))


### Bug Fixes

* disable agmsg self naming in Agent Board ([#517](https://github.com/tomo-chan/panemux/issues/517)) ([5eacd5e](https://github.com/tomo-chan/panemux/commit/5eacd5ea92ccce7420a9bc08cc8c10f06828cb40))

## [0.29.0](https://github.com/tomo-chan/panemux/compare/v0.28.0...v0.29.0) (2026-11-06)


### Features

* add task table view and sortable columns ([#489](https://github.com/tomo-chan/panemux/issues/489)) ([73ab20d](https://github.com/tomo-chan/panemux/commit/73ab20d3dd36562a83c62de1784fdcef2fc6ac12))
* align task board groups across state columns ([#500](https://github.com/tomo-chan/panemux/issues/500)) ([896b90f](https://github.com/tomo-chan/panemux/commit/896b90f52bb2019db6c921805297fcb16b1605c8))
* choose the workspace when opening a pane from the task dashboard ([#496](https://github.com/tomo-chan/panemux/issues/496)) ([a2839a3](https://github.com/tomo-chan/panemux/commit/a2839a3e8e8a0dc4740b9bb4b3000d088c358983))
* persist task dashboard grouping and prepare row sorting ([#488](https://github.com/tomo-chan/panemux/issues/488)) ([c769e8c](https://github.com/tomo-chan/panemux/commit/c769e8c279d4afbd0ad038f5fe7fb2c33118a68e))


### Bug Fixes

* bump pinned agmsg to v1.7.1 ([#482](https://github.com/tomo-chan/panemux/issues/482)) ([f842219](https://github.com/tomo-chan/panemux/commit/f8422194acc27bd66eeb845f153946eb84c99bca))
* keep task board filters across workspace switches ([#483](https://github.com/tomo-chan/panemux/issues/483)) ([befe047](https://github.com/tomo-chan/panemux/commit/befe047253dc883043f2fa57096882fabe91e998))

## [0.28.0](https://github.com/tomo-chan/panemux/compare/v0.27.0...v0.28.0) (2026-11-02)


### Features

* render Mermaid diagrams in isolated Markdown previews ([#477](https://github.com/tomo-chan/panemux/issues/477)) ([ceb42df](https://github.com/tomo-chan/panemux/commit/ceb42df5d66dbd6ae75075dc2ab275399270218d))

## [0.27.0](https://github.com/tomo-chan/panemux/compare/v0.26.0...v0.27.0) (2026-10-31)


### Features

* add host tool update coordination and input streaming ([#448](https://github.com/tomo-chan/panemux/issues/448)) ([b521a6e](https://github.com/tomo-chan/panemux/commit/b521a6e706bab79547d8e28c42d9b08797908e04))
* automatically update pinned agmsg across hosts ([#456](https://github.com/tomo-chan/panemux/issues/456)) ([77befdf](https://github.com/tomo-chan/panemux/commit/77befdf9ce850f34bd7bafd9b1d0a745cdadb7a8))
* install pinned agmsg from host menus ([#453](https://github.com/tomo-chan/panemux/issues/453)) ([56dece3](https://github.com/tomo-chan/panemux/commit/56dece39ec5a61b90e4624dc18d30dd56842505b))
* make agent board participation global ([#447](https://github.com/tomo-chan/panemux/issues/447)) ([4bd4e42](https://github.com/tomo-chan/panemux/commit/4bd4e423365c6ea516681820328fe6620f68cedc))
* report agent capabilities in GET /api/tasks ([#421](https://github.com/tomo-chan/panemux/issues/421)) ([d2ac144](https://github.com/tomo-chan/panemux/commit/d2ac144caf50877935a528b4e0dc92de8b4ec8e4))
* show agents and their operations from the agent capabilities on the dashboard ([#422](https://github.com/tomo-chan/panemux/issues/422)) ([4bfa251](https://github.com/tomo-chan/panemux/commit/4bfa251e9b11a7a17bcb5f0f20807ff0b45f3d09))


### Bug Fixes

* bump pinned agmsg to v1.7.0 ([#466](https://github.com/tomo-chan/panemux/issues/466)) ([1bd5f08](https://github.com/tomo-chan/panemux/commit/1bd5f080b8c419510891d923fe1a3ed8f2b4dd76))
* close a ProxyCommand transport exactly once ([#454](https://github.com/tomo-chan/panemux/issues/454)) ([c451715](https://github.com/tomo-chan/panemux/commit/c451715e5c0a5eccf45f9140edc80a14393d21cf))
* enable URL opening from host terminal popups ([#458](https://github.com/tomo-chan/panemux/issues/458)) ([a32657d](https://github.com/tomo-chan/panemux/commit/a32657d62f322912c7a7ea08dec4fc7e4d147fe0))
* make internal/tasks tests pass on ubuntu-26.04 runners ([#424](https://github.com/tomo-chan/panemux/issues/424)) ([3a19cd2](https://github.com/tomo-chan/panemux/commit/3a19cd2f652edea1aa928702fe9aac7155b12ec5))
* start dashboard tasks through the user's login shell so rc exports reach the agent ([#446](https://github.com/tomo-chan/panemux/issues/446)) ([588db3e](https://github.com/tomo-chan/panemux/commit/588db3ef955a59147051f3fc545e85cef17fd3dd))

## [0.26.0](https://github.com/tomo-chan/panemux/compare/v0.25.0...v0.26.0) (2026-10-18)


### Features

* add the agent registry for agent IDs, aliases and process rules ([#378](https://github.com/tomo-chan/panemux/issues/378)) ([9aeb984](https://github.com/tomo-chan/panemux/commit/9aeb98440bf658d3c99fbfb0b4b85261c8c0297e))
* install the codex permission hook from the host menu ([#398](https://github.com/tomo-chan/panemux/issues/398)) ([30aa6ac](https://github.com/tomo-chan/panemux/commit/30aa6ac0239f378a141fa1866ef72b6921fa7483))
* launch and resume tasks through per-agent adapters ([#414](https://github.com/tomo-chan/panemux/issues/414)) ([22393fe](https://github.com/tomo-chan/panemux/commit/22393fea9c04b67729148cabd0fef6ae574ced09)), closes [#374](https://github.com/tomo-chan/panemux/issues/374)
* notify codex approval waits on SSH hosts ([#393](https://github.com/tomo-chan/panemux/issues/393)) ([c627fb3](https://github.com/tomo-chan/panemux/commit/c627fb3f97199c2aae38d0a6f69c1bb79d6b661d))
* preview local HTML and Markdown beside the terminal ([#390](https://github.com/tomo-chan/panemux/issues/390)) ([17dcfec](https://github.com/tomo-chan/panemux/commit/17dcfec3fa13388e94c345b78fdeed375aaaa0b5))
* preview localhost URLs and route every terminal URL through one opener ([#397](https://github.com/tomo-chan/panemux/issues/397)) ([880f9c5](https://github.com/tomo-chan/panemux/commit/880f9c5b0776109bbe7bf7303102fce6cc216e27))
* preview SSH hosts' files and relay their localhost URLs ([#399](https://github.com/tomo-chan/panemux/issues/399)) ([93c0077](https://github.com/tomo-chan/panemux/commit/93c0077db5b006e893d3c704e5e5d95537af2738))
* probe agent CLIs and detect unknown agent formats per host ([#395](https://github.com/tomo-chan/panemux/issues/395)) ([7f3422a](https://github.com/tomo-chan/panemux/commit/7f3422aaf7a08f1073b868db6a8a18e67145ba0c))
* show codex permission waits in their pane with Input given ([#406](https://github.com/tomo-chan/panemux/issues/406)) ([7acb8be](https://github.com/tomo-chan/panemux/commit/7acb8be63ea6228e118ed88f6b07c8d8db152684))
* show local codex approval waits and clear them with Input given ([#388](https://github.com/tomo-chan/panemux/issues/388)) ([e461b78](https://github.com/tomo-chan/panemux/commit/e461b7822c90fc52662ba10f4592c2dfa611bcbd))
* update the codex permission hook by itself on hosts that turn it on ([#403](https://github.com/tomo-chan/panemux/issues/403)) ([a1c6af2](https://github.com/tomo-chan/panemux/commit/a1c6af2c5fe0052be046883a17ac14a4349d4f12))


### Bug Fixes

* bound the stop hook's stdin read when timeout is missing ([#369](https://github.com/tomo-chan/panemux/issues/369)) ([82d418d](https://github.com/tomo-chan/panemux/commit/82d418d7e2adad9667e163b7f9c6da0bd12ecab5))
* guard all APIs and WebSockets with one browser origin policy ([#361](https://github.com/tomo-chan/panemux/issues/361)) ([f893845](https://github.com/tomo-chan/panemux/commit/f8938455e13c39941aabcb044a6f9edb53637bb4))
* run hook checks in the worktree that holds the edited file ([#368](https://github.com/tomo-chan/panemux/issues/368)) ([588e470](https://github.com/tomo-chan/panemux/commit/588e47011fa6b6e6c2df7e009b467a7d084cd4b7))
* skip nested checkouts in the docs-links check ([#371](https://github.com/tomo-chan/panemux/issues/371)) ([2006249](https://github.com/tomo-chan/panemux/commit/20062493d85c9a61efba86816f82643f15a3488f))

## [0.25.0](https://github.com/tomo-chan/panemux/compare/v0.24.0...v0.25.0) (2026-10-10)


### Features

* add Codex task summaries to dashboard ([#331](https://github.com/tomo-chan/panemux/issues/331)) ([e78dfac](https://github.com/tomo-chan/panemux/commit/e78dfac11a49cdc84ffa8e44bf9898036e304430))
* cut the cost of task summaries with a fixed system prompt and Haiku ([#356](https://github.com/tomo-chan/panemux/issues/356)) ([62021a2](https://github.com/tomo-chan/panemux/commit/62021a2c4aaf89cee8b9a3af10ecda74e4d7ee75))
* open a terminal on a host from its chip on the task dashboard ([#340](https://github.com/tomo-chan/panemux/issues/340)) ([d3c0a0f](https://github.com/tomo-chan/panemux/commit/d3c0a0f2c30aa240a124c568f3d19a0747dc8c9e))
* persist task summaries and reuse them by input hash ([#354](https://github.com/tomo-chan/panemux/issues/354)) ([ee48b61](https://github.com/tomo-chan/panemux/commit/ee48b61ffd50e58d17ce60c72b88e3c1113000ce))
* search the tmux session name and summary text in the task board filter ([#344](https://github.com/tomo-chan/panemux/issues/344)) ([35dc94a](https://github.com/tomo-chan/panemux/commit/35dc94ae3363aa125fc76b92e6ea5563896d7e8b))
* show unreadable Claude Code state files as diagnostics, not tasks ([#337](https://github.com/tomo-chan/panemux/issues/337)) ([b455f8f](https://github.com/tomo-chan/panemux/commit/b455f8fa8760f02489695c15efc562c52dd4640a))
* suggest labels used before when labelling a task ([#329](https://github.com/tomo-chan/panemux/issues/329)) ([276cb45](https://github.com/tomo-chan/panemux/commit/276cb4546ea59abf7ecad3d5c530c5acbc36f475))
* suggest working directories used on the host in New task ([#333](https://github.com/tomo-chan/panemux/issues/333)) ([c9f0bae](https://github.com/tomo-chan/panemux/commit/c9f0bae1b4295ed60c623a634980d85b21bd5590))


### Bug Fixes

* keep make screenshots and its helper tests working outside the sandbox ([#351](https://github.com/tomo-chan/panemux/issues/351)) ([e557907](https://github.com/tomo-chan/panemux/commit/e557907b278bcb2c60873d5746f9aeb58033c81e))
* separate WebSocket routes and enforce browser authority checks ([#317](https://github.com/tomo-chan/panemux/issues/317)) ([6d396f2](https://github.com/tomo-chan/panemux/commit/6d396f261a9922b8a118fbe0b26771cfd5d7d575))
* show browser approval in new ssh_tmux sessions ([#341](https://github.com/tomo-chan/panemux/issues/341)) ([f96e3af](https://github.com/tomo-chan/panemux/commit/f96e3afc6a7d6c384d237ff1a5e13202f1c46e93))

## [0.24.0](https://github.com/tomo-chan/panemux/compare/v0.23.0...v0.24.0) (2026-10-04)


### Features

* lightweight running-task collection and stable wait signatures for input-wait notifications ([#290](https://github.com/tomo-chan/panemux/issues/290)) ([1c706bb](https://github.com/tomo-chan/panemux/commit/1c706bbd88965cfc23d7705a042e7fe2a953bdec))
* manage the task dashboard's hosts (ssh_connections) from the dashboard ([#282](https://github.com/tomo-chan/panemux/issues/282)) ([043a619](https://github.com/tomo-chan/panemux/commit/043a619488bd5abb8967f4dcabd70e0ab459bbfb))
* open a temporary tmux attach for a task from the task dashboard (backend) ([#286](https://github.com/tomo-chan/panemux/issues/286)) ([c8f7b81](https://github.com/tomo-chan/panemux/commit/c8f7b8164972904b532796b44afed95c82808add))
* project task events onto attention, notifications and the task dashboard ([#300](https://github.com/tomo-chan/panemux/issues/300)) ([f42741f](https://github.com/tomo-chan/panemux/commit/f42741f456a4a1376d8be3c30b7aaf4a9afddfe0))
* publish task state changes from the server over /ws/tasks/events ([#299](https://github.com/tomo-chan/panemux/issues/299)) ([cb98ede](https://github.com/tomo-chan/panemux/commit/cb98ede39892f8e81416afb36ebf7d8dddeebbd6))
* type into a waiting or idle task from a popup on the task dashboard ([#287](https://github.com/tomo-chan/panemux/issues/287)) ([01606bc](https://github.com/tomo-chan/panemux/commit/01606bcf70df7e104e268afd1c97d198aafc91b8))


### Bug Fixes

* isolate fixture tmux servers from the caller ([#308](https://github.com/tomo-chan/panemux/issues/308)) ([5c55175](https://github.com/tomo-chan/panemux/commit/5c55175b6968823fbde015f548a4bf4066bc3ee4))

## [0.23.0](https://github.com/tomo-chan/panemux/compare/v0.22.0...v0.23.0) (2026-09-29)


### Features

* let an ssh_connections entry be just a name, taking its details from ~/.ssh/config ([#274](https://github.com/tomo-chan/panemux/issues/274)) ([a4e6d5f](https://github.com/tomo-chan/panemux/commit/a4e6d5f58a53804966224460a9b3c86c2b5680bc))

## [0.22.0](https://github.com/tomo-chan/panemux/compare/v0.21.0...v0.22.0) (2026-09-29)


### Features

* go to the pane an agent outside tmux runs in ([#260](https://github.com/tomo-chan/panemux/issues/260)) ([edaae60](https://github.com/tomo-chan/panemux/commit/edaae609affad2424c326b10a05172335eab615d))
* link a task's closing issues and autolinked references on the task dashboard ([#261](https://github.com/tomo-chan/panemux/issues/261)) ([76c809a](https://github.com/tomo-chan/panemux/commit/76c809a8223bb13d8bab71ab084d613c53695f46))
* list, start and resume codex tasks on the task dashboard ([#271](https://github.com/tomo-chan/panemux/issues/271)) ([80ddbae](https://github.com/tomo-chan/panemux/commit/80ddbae783cae96589acddf147ceca2efebb43e7))
* read PANEMUX_PANE_ID on macOS hosts through ps -E ([#269](https://github.com/tomo-chan/panemux/issues/269)) ([7fce909](https://github.com/tomo-chan/panemux/commit/7fce909f26cb258499bb4f4cd00ec4d79dbe0cf0))
* record tasks as done and label them on the task dashboard ([#262](https://github.com/tomo-chan/panemux/issues/262)) ([d413237](https://github.com/tomo-chan/panemux/commit/d4132370a3d49083159afee71a32f71bde5f113c))
* start and resume claude tasks from the task dashboard ([#265](https://github.com/tomo-chan/panemux/issues/265)) ([3e84ad6](https://github.com/tomo-chan/panemux/commit/3e84ad6bf013db7a772c9a91d7a7849cefd8bdc2))
* summarize each task's work and what is left on the task dashboard ([#268](https://github.com/tomo-chan/panemux/issues/268)) ([304fd7c](https://github.com/tomo-chan/panemux/commit/304fd7c2bb364361fd0eb164440fa15cc000af91))

## [0.21.0](https://github.com/tomo-chan/panemux/compare/v0.20.5...v0.21.0) (2026-09-26)


### Features

* add a cross-host task dashboard for agent sessions ([#252](https://github.com/tomo-chan/panemux/issues/252) stage 1) ([#253](https://github.com/tomo-chan/panemux/issues/253)) ([a5fe386](https://github.com/tomo-chan/panemux/commit/a5fe38630a26bb0d78c2d0fbcb12413f1ccf27ae))
* add Agent Board dashboard UI and finish command palette tests (issue [#165](https://github.com/tomo-chan/panemux/issues/165) Phase 3) ([#171](https://github.com/tomo-chan/panemux/issues/171)) ([5ad3dae](https://github.com/tomo-chan/panemux/commit/5ad3dae1f1cc387e82b4671f8ac403f4d6fb011a))
* add Agent Board foundation (config, session capabilities, board internals) ([#166](https://github.com/tomo-chan/panemux/issues/166)) ([a65c7a0](https://github.com/tomo-chan/panemux/commit/a65c7a0902e2389e00e28cc484a703e4010299e5))
* add agmsg compatibility contract Tier 2 CI job and fix the cursor bug it found ([#176](https://github.com/tomo-chan/panemux/issues/176)) ([ad0517b](https://github.com/tomo-chan/panemux/commit/ad0517b45edea66f8e972f78dd811d6093ec66be))
* forward pane loopback callback ports and intercept browser opens ([#177](https://github.com/tomo-chan/panemux/issues/177)) ([b93051f](https://github.com/tomo-chan/panemux/commit/b93051ffba75d3ec5c2d9a5b4a3daabcd9d65379))
* implement Agent Board bootstrap flow ([#169](https://github.com/tomo-chan/panemux/issues/169)) ([8fe12fc](https://github.com/tomo-chan/panemux/commit/8fe12fc061b0511e7b4fb2b8fa8879f7f08b256f))
* implement Agent Board command center (issue [#165](https://github.com/tomo-chan/panemux/issues/165) Phase 2) ([#170](https://github.com/tomo-chan/panemux/issues/170)) ([ec713a6](https://github.com/tomo-chan/panemux/commit/ec713a65878c590e2211b979c19aaf82a0c8ed49))
* make the mutation gate fail on a finding ([#239](https://github.com/tomo-chan/panemux/issues/239)) ([f7c8cd0](https://github.com/tomo-chan/panemux/commit/f7c8cd01eb79878fd135a93f2b9c6695a0b452cc))
* model-check ownSendLedger with TLA+ and replay the Go code against it ([#243](https://github.com/tomo-chan/panemux/issues/243)) ([b0b71e1](https://github.com/tomo-chan/panemux/commit/b0b71e1ab7bc9e6f1bdb40180b0186a357e1bd5e))
* relay agent board messages and expose REST status/messages/broadcast ([#167](https://github.com/tomo-chan/panemux/issues/167)) ([12b7241](https://github.com/tomo-chan/panemux/commit/12b724184de16f257b03c6dbb623960346f3bfec))


### Bug Fixes

* always serve a layout node the dashboard can parse ([#198](https://github.com/tomo-chan/panemux/issues/198)) ([baaa766](https://github.com/tomo-chan/panemux/commit/baaa7663d2ec24d933d2b817d95365a470c9de88))
* exclude CJK punctuation from terminal URL link detection ([#174](https://github.com/tomo-chan/panemux/issues/174)) ([e3474c1](https://github.com/tomo-chan/panemux/commit/e3474c13425a396638c38a35b8aa83569dab53d4)), closes [#173](https://github.com/tomo-chan/panemux/issues/173)
* find a remote Claude transcript whose project dir was encoded differently ([#242](https://github.com/tomo-chan/panemux/issues/242)) ([c8dae81](https://github.com/tomo-chan/panemux/commit/c8dae8130b1a2ead6b8f4bc46252982c5cacde50)), closes [#119](https://github.com/tomo-chan/panemux/issues/119)
* four backlog items — drain ordering, warning streaks, JSON-RPC shape, cache-dir seam ([#234](https://github.com/tomo-chan/panemux/issues/234)) ([e297541](https://github.com/tomo-chan/panemux/commit/e297541cc740c56f4ef86e5f3548c660cd36d331)), closes [#230](https://github.com/tomo-chan/panemux/issues/230) [#218](https://github.com/tomo-chan/panemux/issues/218) [#210](https://github.com/tomo-chan/panemux/issues/210) [#226](https://github.com/tomo-chan/panemux/issues/226) [#227](https://github.com/tomo-chan/panemux/issues/227)
* join wrapped URLs inside TUI borders ([#244](https://github.com/tomo-chan/panemux/issues/244)) ([c4f8ba3](https://github.com/tomo-chan/panemux/commit/c4f8ba3c4e2920e06bfd5bcef62ad711a4c79d31))
* make //mutation:exempt waive a mutant type, not a whole line ([#236](https://github.com/tomo-chan/panemux/issues/236)) ([1d5d5e4](https://github.com/tomo-chan/panemux/commit/1d5d5e41b64c91afe4309fb1a81e5fd57404faba))
* put the denominator in the mutation headline, and say when nothing was measured ([#237](https://github.com/tomo-chan/panemux/issues/237)) ([b105cb0](https://github.com/tomo-chan/panemux/commit/b105cb0f720197eb0de05016fb7af9dccd80ba46))
* repair a macOS-bash-specific test and shell-script bug found while fixing it ([#233](https://github.com/tomo-chan/panemux/issues/233)) ([4384390](https://github.com/tomo-chan/panemux/commit/4384390c7ef8dbc41f6b04cc1ec4a7e68b257f64))
* report a failed command-center history write as a warning on the done frame ([#228](https://github.com/tomo-chan/panemux/issues/228)) ([19ba7a9](https://github.com/tomo-chan/panemux/commit/19ba7a9df1ac475924f41d747795dbc6047f2b15))
* report a mutant that reached no verdict as undecided, not as passing ([#235](https://github.com/tomo-chan/panemux/issues/235)) ([623b744](https://github.com/tomo-chan/panemux/commit/623b744521fe098b3a32c392c6f7da501287bc36))
* roll back the in-memory config when a mutation cannot be saved ([#204](https://github.com/tomo-chan/panemux/issues/204)) ([#207](https://github.com/tomo-chan/panemux/issues/207)) ([1b5ec05](https://github.com/tomo-chan/panemux/commit/1b5ec05c20274c9ee582e6e68543e85113393b43))
* work through the oldest open issues ([#64](https://github.com/tomo-chan/panemux/issues/64), [#66](https://github.com/tomo-chan/panemux/issues/66), [#70](https://github.com/tomo-chan/panemux/issues/70), [#78](https://github.com/tomo-chan/panemux/issues/78), [#79](https://github.com/tomo-chan/panemux/issues/79), [#119](https://github.com/tomo-chan/panemux/issues/119), [#147](https://github.com/tomo-chan/panemux/issues/147), [#175](https://github.com/tomo-chan/panemux/issues/175), [#178](https://github.com/tomo-chan/panemux/issues/178) G5) ([#240](https://github.com/tomo-chan/panemux/issues/240)) ([52ee181](https://github.com/tomo-chan/panemux/commit/52ee1816113529250741865eaa40c1ecb2ba1da6))

## [0.20.5](https://github.com/tomo-chan/panemux/compare/v0.20.4...v0.20.5) (2026-07-21)


### Bug Fixes

* pass configured cwd to local tmux sessions ([#159](https://github.com/tomo-chan/panemux/issues/159)) ([4e5f996](https://github.com/tomo-chan/panemux/commit/4e5f996a505fa5b59fac354ab25d540bdd9f885b))

## [0.20.4](https://github.com/tomo-chan/panemux/compare/v0.20.3...v0.20.4) (2026-07-10)


### Bug Fixes

* detect Claude worktree switches via Bash cd, not only top-level cwd ([#155](https://github.com/tomo-chan/panemux/issues/155)) ([302a965](https://github.com/tomo-chan/panemux/commit/302a965e0fce4b067fba092a5c978e4715681561))

## [0.20.3](https://github.com/tomo-chan/panemux/compare/v0.20.2...v0.20.3) (2026-07-10)


### Bug Fixes

* keep pane header worktree/PR info fresh after claude --resume ([#151](https://github.com/tomo-chan/panemux/issues/151)) ([dd2be4b](https://github.com/tomo-chan/panemux/commit/dd2be4bc3b03820555b4fe93117f9a074c299780))

## [0.20.2](https://github.com/tomo-chan/panemux/compare/v0.20.1...v0.20.2) (2026-07-06)


### Bug Fixes

* detect worktrees from Claude subagent transcripts, show multiple PRs ([#149](https://github.com/tomo-chan/panemux/issues/149)) ([ccde544](https://github.com/tomo-chan/panemux/commit/ccde544b755071438fca674fbcf272dc63ec9f33))

## [0.20.1](https://github.com/tomo-chan/panemux/compare/v0.20.0...v0.20.1) (2026-07-03)


### Bug Fixes

* stop ssh/ssh+tmux panes from getting stuck reconnecting forever ([#146](https://github.com/tomo-chan/panemux/issues/146)) ([cd085b1](https://github.com/tomo-chan/panemux/commit/cd085b1b39c0f96dfe41aa3fda7aad0208edfa77))

## [0.20.0](https://github.com/tomo-chan/panemux/compare/v0.19.0...v0.20.0) (2026-06-24)


### Features

* resize vertical workspace bar ([#142](https://github.com/tomo-chan/panemux/issues/142)) ([1800065](https://github.com/tomo-chan/panemux/commit/18000657d7e1bcaeb04f3b7d0d6417b72249310b))

## [0.19.0](https://github.com/tomo-chan/panemux/compare/v0.18.8...v0.19.0) (2026-06-22)


### Features

* add workspace overview dashboard ([#137](https://github.com/tomo-chan/panemux/issues/137)) ([66f0ac2](https://github.com/tomo-chan/panemux/commit/66f0ac2cc0b9899bd9934151f114664cbb07ab98))

## [0.18.8](https://github.com/tomo-chan/panemux/compare/v0.18.7...v0.18.8) (2026-06-20)


### Bug Fixes

* preserve maximize state across workspace switches ([#138](https://github.com/tomo-chan/panemux/issues/138)) ([004aaf5](https://github.com/tomo-chan/panemux/commit/004aaf5efd15c77cce040e3599d7cb26a54dae14))

## [0.18.7](https://github.com/tomo-chan/panemux/compare/v0.18.6...v0.18.7) (2026-06-17)


### Bug Fixes

* handle large interactive agent session logs ([#130](https://github.com/tomo-chan/panemux/issues/130)) ([5cb4fd6](https://github.com/tomo-chan/panemux/commit/5cb4fd6e91c0c4dd9bf2cf6746c47ef59ec904d6))
* reduce git-info polling and session log reads ([#133](https://github.com/tomo-chan/panemux/issues/133)) ([eacde38](https://github.com/tomo-chan/panemux/commit/eacde38cbde0a282788b2240753a42ad0539c55d))

## [0.18.6](https://github.com/tomo-chan/panemux/compare/v0.18.5...v0.18.6) (2026-06-15)


### Bug Fixes

* add cross-platform tmux selection modifier ([#126](https://github.com/tomo-chan/panemux/issues/126)) ([a3a5858](https://github.com/tomo-chan/panemux/commit/a3a5858938f33df309b8459e51476333cb6fb400))

## [0.18.5](https://github.com/tomo-chan/panemux/compare/v0.18.4...v0.18.5) (2026-06-14)


### Bug Fixes

* prefer claude transcript cwd for workdir detection ([#123](https://github.com/tomo-chan/panemux/issues/123)) ([e4b54ca](https://github.com/tomo-chan/panemux/commit/e4b54ca5a4085735c9f4d82142fbed1acf6a240f))

## [0.18.4](https://github.com/tomo-chan/panemux/compare/v0.18.3...v0.18.4) (2026-06-14)


### Bug Fixes

* improve git context error diagnostics ([#121](https://github.com/tomo-chan/panemux/issues/121)) ([96875f6](https://github.com/tomo-chan/panemux/commit/96875f613ebeeef3cfa7b375c17a4004d4e1df5a))

## [0.18.3](https://github.com/tomo-chan/panemux/compare/v0.18.2...v0.18.3) (2026-06-10)


### Bug Fixes

* normalize claude transcript project dir names ([#118](https://github.com/tomo-chan/panemux/issues/118)) ([d834d42](https://github.com/tomo-chan/panemux/commit/d834d421ea02f484f3c1fa757e800bf1bbd80df3))

## [0.18.2](https://github.com/tomo-chan/panemux/compare/v0.18.1...v0.18.2) (2026-06-10)


### Bug Fixes

* resolve remote Claude worktree headers ([#116](https://github.com/tomo-chan/panemux/issues/116)) ([04fa53e](https://github.com/tomo-chan/panemux/commit/04fa53ef8aa552de90009aa6a76d6b28b4ec6a85))

## [0.18.1](https://github.com/tomo-chan/panemux/compare/v0.18.0...v0.18.1) (2026-06-07)


### Bug Fixes

* keep agent worktree git context after exit ([#110](https://github.com/tomo-chan/panemux/issues/110)) ([327a393](https://github.com/tomo-chan/panemux/commit/327a3934228be4cd7ba45eed528d1e1e545c11b1))
* reconnect disconnected SSH sessions ([#113](https://github.com/tomo-chan/panemux/issues/113)) ([fd7313b](https://github.com/tomo-chan/panemux/commit/fd7313be8c655f071f7167fa47731ebb5e3fee63))

## [0.18.0](https://github.com/tomo-chan/panemux/compare/v0.17.4...v0.18.0) (2026-05-30)


### Features

* link pane header repo name to repository page ([#108](https://github.com/tomo-chan/panemux/issues/108)) ([d60f129](https://github.com/tomo-chan/panemux/commit/d60f129e849b69721cb0d0d2e12c208712e098da))

## [0.17.4](https://github.com/tomo-chan/panemux/compare/v0.17.3...v0.17.4) (2026-05-20)


### Bug Fixes

* detect ssh tmux git-info worktree correctly ([#106](https://github.com/tomo-chan/panemux/issues/106)) ([3621b00](https://github.com/tomo-chan/panemux/commit/3621b00662a0458cb54e3c48d721e30bd4df2eb7))

## [0.17.3](https://github.com/tomo-chan/panemux/compare/v0.17.2...v0.17.3) (2026-05-20)


### Bug Fixes

* detect codex root process in tmux worktrees ([#104](https://github.com/tomo-chan/panemux/issues/104)) ([da7c303](https://github.com/tomo-chan/panemux/commit/da7c3037ffc2d3958d2bbaf50e14220c6c4b8d67))

## [0.17.2](https://github.com/tomo-chan/panemux/compare/v0.17.1...v0.17.2) (2026-05-19)


### Bug Fixes

* restore git header for ssh and ssh tmux panes ([#102](https://github.com/tomo-chan/panemux/issues/102)) ([3f76f7e](https://github.com/tomo-chan/panemux/commit/3f76f7ec1c478b5f4bb75dc22180aa6f48a79261))

## [0.17.1](https://github.com/tomo-chan/panemux/compare/v0.17.0...v0.17.1) (2026-05-18)


### Bug Fixes

* restore known_hosts SHA-1 compatibility ([#99](https://github.com/tomo-chan/panemux/issues/99)) ([6b53e6e](https://github.com/tomo-chan/panemux/commit/6b53e6e7e6d6abf433f62fa4bcd120e25080e978))

## [0.17.0](https://github.com/tomo-chan/panemux/compare/v0.16.0...v0.17.0) (2026-05-17)


### Features

* allow pane moves across workspaces ([#97](https://github.com/tomo-chan/panemux/issues/97)) ([fe55609](https://github.com/tomo-chan/panemux/commit/fe55609d4db21b0eb2f04da84efc7e9c47cbb685))

## [0.16.0](https://github.com/tomo-chan/panemux/compare/v0.15.0...v0.16.0) (2026-05-17)


### Features

* show linked pull requests in pane headers ([#93](https://github.com/tomo-chan/panemux/issues/93)) ([a0cda2c](https://github.com/tomo-chan/panemux/commit/a0cda2c703c8705568658ae5f177a99406f0622b))


### Bug Fixes

* open VSCode in active agent worktree ([#94](https://github.com/tomo-chan/panemux/issues/94)) ([890e4a0](https://github.com/tomo-chan/panemux/commit/890e4a0555404e987a03c4fb793665dd67418b91))
* resolve codex worktree git context across session types ([#95](https://github.com/tomo-chan/panemux/issues/95)) ([8b118cd](https://github.com/tomo-chan/panemux/commit/8b118cdcc5d9f647b56257ffdfa7e2a8845d7898))

## [0.15.0](https://github.com/tomo-chan/panemux/compare/v0.14.0...v0.15.0) (2026-05-16)


### Features

* add directory browser for pane working directories ([#91](https://github.com/tomo-chan/panemux/issues/91)) ([399a909](https://github.com/tomo-chan/panemux/commit/399a9092666ee0035316c28743af16700aa6e67b))

## [0.14.0](https://github.com/tomo-chan/panemux/compare/v0.13.2...v0.14.0) (2026-05-16)


### Features

* add persistent pane layout editing ([#89](https://github.com/tomo-chan/panemux/issues/89)) ([201ccd5](https://github.com/tomo-chan/panemux/commit/201ccd59fac1b087aeb64d46ad090dee2d32b906))

## [0.13.2](https://github.com/tomo-chan/panemux/compare/v0.13.1...v0.13.2) (2026-05-14)


### Bug Fixes

* suppress replay-generated terminal input ([#87](https://github.com/tomo-chan/panemux/issues/87)) ([edfec67](https://github.com/tomo-chan/panemux/commit/edfec6788adb3837e0e9086e3397e177c54ccc71))

## [0.13.1](https://github.com/tomo-chan/panemux/compare/v0.13.0...v0.13.1) (2026-05-10)


### Bug Fixes

* reduce duplicate attention notifications ([#85](https://github.com/tomo-chan/panemux/issues/85)) ([c763c63](https://github.com/tomo-chan/panemux/commit/c763c635187059bc6cfd35271ad868df4437c0ff))
* tone down terminal scrollbar chrome ([#84](https://github.com/tomo-chan/panemux/issues/84)) ([68b989d](https://github.com/tomo-chan/panemux/commit/68b989da16e69081afd7f4f633a08ecb6cb8be79))

## [0.13.0](https://github.com/tomo-chan/panemux/compare/v0.12.0...v0.13.0) (2026-05-09)


### Features

* expand approval prompt notifications ([#82](https://github.com/tomo-chan/panemux/issues/82)) ([2139616](https://github.com/tomo-chan/panemux/commit/2139616040636b2d26ce3c7a29f54c66fe537eca))


### Bug Fixes

* harden WebSocket, CORS, security headers, and input validation ([#81](https://github.com/tomo-chan/panemux/issues/81)) ([3e56f0c](https://github.com/tomo-chan/panemux/commit/3e56f0cfec1a6c05aeccc498f797c726d41bec44))

## [0.12.0](https://github.com/tomo-chan/panemux/compare/v0.11.0...v0.12.0) (2026-05-09)


### Features

* add agent attention notifications ([#74](https://github.com/tomo-chan/panemux/issues/74)) ([8b51f8f](https://github.com/tomo-chan/panemux/commit/8b51f8f92562ad60fd95384f80056214ea983a53))
* add workspace rename ([#72](https://github.com/tomo-chan/panemux/issues/72)) ([d9d3e77](https://github.com/tomo-chan/panemux/commit/d9d3e77e3b41e2d4806f1275518c4bef74c5d649))
* allow workspace tab position changes ([#73](https://github.com/tomo-chan/panemux/issues/73)) ([a7826ae](https://github.com/tomo-chan/panemux/commit/a7826ae133c2af7ade751b89cb81ac7b9424a7e3))


### Bug Fixes

* repaint terminal after workspace switches ([#75](https://github.com/tomo-chan/panemux/issues/75)) ([22b76be](https://github.com/tomo-chan/panemux/commit/22b76be96be2ab422a216a1e033ab20405203469))
* replay terminal output after workspace switches ([#76](https://github.com/tomo-chan/panemux/issues/76)) ([ad3a9f8](https://github.com/tomo-chan/panemux/commit/ad3a9f838d2ab7d4bee7b91e7c9a6b8a35a4a9ca))
* restore hidden workspace attention notifications ([#77](https://github.com/tomo-chan/panemux/issues/77)) ([9586746](https://github.com/tomo-chan/panemux/commit/95867464d1fa7379ccd0d0b07a61575e713bc328))

## [0.11.0](https://github.com/tomo-chan/panemux/compare/v0.10.0...v0.11.0) (2026-04-29)


### Features

* add workspace tabs ([#69](https://github.com/tomo-chan/panemux/issues/69)) ([d720a17](https://github.com/tomo-chan/panemux/commit/d720a170d893061e7f377dfb924e1adf1faf5378))

## [0.10.0](https://github.com/tomo-chan/panemux/compare/v0.9.0...v0.10.0) (2026-04-25)


### Features

* add golangci-lint v2 to lint pipeline and CI ([#58](https://github.com/tomo-chan/panemux/issues/58)) ([7082159](https://github.com/tomo-chan/panemux/commit/708215972cc8278476c880cad6af4e9d172e3886))


### Bug Fixes

* tighten config permissions with gosec lint ([#67](https://github.com/tomo-chan/panemux/issues/67)) ([40c54b5](https://github.com/tomo-chan/panemux/commit/40c54b510f77c623bf5baabcfc87b8c9de76a92e))

## [0.9.0](https://github.com/tomo-chan/panemux/compare/v0.8.0...v0.9.0) (2026-04-01)


### Features

* auto-detect default shell per connection in pane settings ([#53](https://github.com/tomo-chan/panemux/issues/53)) ([9daf8d8](https://github.com/tomo-chan/panemux/commit/9daf8d88333b492c550abdbac91fc0686fbb18c0))

## [0.8.0](https://github.com/tomo-chan/panemux/compare/v0.7.1...v0.8.0) (2026-03-31)


### Features

* inherit source pane settings when splitting a panel ([#54](https://github.com/tomo-chan/panemux/issues/54)) ([a78edf6](https://github.com/tomo-chan/panemux/commit/a78edf66323e4f012bc2be5738849f58c91b8178))
* show git repository info in pane header ([#52](https://github.com/tomo-chan/panemux/issues/52)) ([64bb894](https://github.com/tomo-chan/panemux/commit/64bb8941dc2ce92f6f1df12e2faef78420c56d66))

## [0.7.1](https://github.com/tomo-chan/panemux/compare/v0.7.0...v0.7.1) (2026-03-26)


### Bug Fixes

* detect interactive shell CWD for SSH sessions ([#49](https://github.com/tomo-chan/panemux/issues/49)) ([449477b](https://github.com/tomo-chan/panemux/commit/449477b5f24b0aafed65b5e6a4e6caa24951d9a3))

## [0.7.0](https://github.com/tomo-chan/panemux/compare/v0.6.0...v0.7.0) (2026-03-25)


### Features

* show status bar by default ([#46](https://github.com/tomo-chan/panemux/issues/46)) ([5a9bb64](https://github.com/tomo-chan/panemux/commit/5a9bb644d33b86c7de453a32b6b021e6b413af39))
* support ProxyJump for SSH sessions ([#45](https://github.com/tomo-chan/panemux/issues/45)) ([a3831c6](https://github.com/tomo-chan/panemux/commit/a3831c60529dcb2692f17b16f91f9b7d18135ba2))

## [0.6.0](https://github.com/tomo-chan/panemux/compare/v0.5.1...v0.6.0) (2026-03-24)


### Features

* add 'Open in VSCode' button to terminal panes ([#36](https://github.com/tomo-chan/panemux/issues/36)) ([2b5e1f1](https://github.com/tomo-chan/panemux/commit/2b5e1f112c963320487f8335232e867a383d4549))

## [0.5.1](https://github.com/tomo-chan/panemux/compare/v0.5.0...v0.5.1) (2026-03-23)


### Bug Fixes

* resolve test failures and act() warnings ([#37](https://github.com/tomo-chan/panemux/issues/37)) ([ce69acc](https://github.com/tomo-chan/panemux/commit/ce69acc8a16a11ea3e0c2ce7c3ac216789370999))

## [0.5.0](https://github.com/tomo-chan/panemux/compare/v0.4.0...v0.5.0) (2026-03-22)


### Features

* full-window drag in edit mode; lock terminal input during edit ([#31](https://github.com/tomo-chan/panemux/issues/31)) ([87ec740](https://github.com/tomo-chan/panemux/commit/87ec74058cba1895a4aa85dca19c938031f7c0ae))
* SSH connection management via ~/.ssh/config (VSCode-style) ([#29](https://github.com/tomo-chan/panemux/issues/29)) ([2056411](https://github.com/tomo-chan/panemux/commit/2056411b6ee5c9262618c4895fd59b80c54c811c))

## [0.4.0](https://github.com/tomo-chan/panemux/compare/v0.3.0...v0.4.0) (2026-03-22)


### Features

* add pane settings dialog for UI-based connection configuration ([#25](https://github.com/tomo-chan/panemux/issues/25)) ([45406a8](https://github.com/tomo-chan/panemux/commit/45406a8cef9587492e1df8c9608d55dc782b5041))
* drag & drop pane reordering in edit mode ([#27](https://github.com/tomo-chan/panemux/issues/27)) ([4b4ddac](https://github.com/tomo-chan/panemux/commit/4b4ddacbab22995fddec3301e21f6ed969bef8a7))

## [0.3.0](https://github.com/tomo-chan/panemux/compare/v0.2.0...v0.3.0) (2026-03-21)


### Features

* add edit mode toggle to gate config file persistence ([#22](https://github.com/tomo-chan/panemux/issues/22)) ([d414aaf](https://github.com/tomo-chan/panemux/commit/d414aaff6cda4ad5e1bb134570da48f0d619bf40))
* default REPO to tomo-chan/panemux ([#24](https://github.com/tomo-chan/panemux/issues/24)) ([7b92ecb](https://github.com/tomo-chan/panemux/commit/7b92ecb60ad8cb4db775e91b7a9c569d0245c639))


### Bug Fixes

* make install.sh POSIX sh compatible ([#23](https://github.com/tomo-chan/panemux/issues/23)) ([4cafd59](https://github.com/tomo-chan/panemux/commit/4cafd5939717d843fad475b740b636301ece8f58))
* show error message and suppress write spam when tmux session exits ([#20](https://github.com/tomo-chan/panemux/issues/20)) ([5bfff9a](https://github.com/tomo-chan/panemux/commit/5bfff9a2d9303d3d41e7fc1b6744c43276962523))
* trigger release workflow on release published event ([#17](https://github.com/tomo-chan/panemux/issues/17)) ([ceef281](https://github.com/tomo-chan/panemux/commit/ceef2819e5a7a5d85b82f3a4c10f858bc526169c))

## [0.2.0](https://github.com/tomo-chan/panemux/compare/v0.1.0...v0.2.0) (2026-03-21)


### Features

* add automated release pipeline ([#3](https://github.com/tomo-chan/panemux/issues/3)) ([a533d64](https://github.com/tomo-chan/panemux/commit/a533d649970644244c04914477ad5a6effb00468))
* add GitHub Actions CI workflow with test reporting ([#2](https://github.com/tomo-chan/panemux/issues/2)) ([ddbecbe](https://github.com/tomo-chan/panemux/commit/ddbecbe84598a0b22a20f761addf3a40c9162476))
* add pane maximize/restore feature ([#1](https://github.com/tomo-chan/panemux/issues/1)) ([405aad7](https://github.com/tomo-chan/panemux/commit/405aad79c61b28fac2f8c653660462f69f0dd58f))
* enlarge pane header buttons for easier clicking ([#14](https://github.com/tomo-chan/panemux/issues/14)) ([29b5bd3](https://github.com/tomo-chan/panemux/commit/29b5bd3d4379a87e47a18798ec39b7544c7d17c0))


### Bug Fixes

* break CodeQL taint chain for go/command-injection alert ([#15](https://github.com/tomo-chan/panemux/issues/15)) ([6b4563d](https://github.com/tomo-chan/panemux/commit/6b4563d4eb11a130b90aa22b2e91e6a9ecf75bca))
* hide split divider when a pane is maximized ([#13](https://github.com/tomo-chan/panemux/issues/13)) ([ff3b94e](https://github.com/tomo-chan/panemux/commit/ff3b94ea52f2b787bcbb2762aa90517f3205020d))
* make check build frontend first so it always tests latest code ([#16](https://github.com/tomo-chan/panemux/issues/16)) ([c6000fc](https://github.com/tomo-chan/panemux/commit/c6000fc5344a407677be6c87bc82f83fc6689a42))
* resolve 4 GitHub code scanning security alerts ([#6](https://github.com/tomo-chan/panemux/issues/6)) ([e43be25](https://github.com/tomo-chan/panemux/commit/e43be25d607f361f2796f1ccf9d06eb90a89c8b3))
* restore terminal after maximize by using CSS instead of duplicate TerminalPane ([#12](https://github.com/tomo-chan/panemux/issues/12)) ([2511bb0](https://github.com/tomo-chan/panemux/commit/2511bb00357e50d3763432503d7085cca6ec2064))
* validate shell against /etc/shells to resolve go/command-injection alert ([#8](https://github.com/tomo-chan/panemux/issues/8)) ([ffe967d](https://github.com/tomo-chan/panemux/commit/ffe967d78ee2650b347c047259897d3be64a57e3))
