# Changelog

## [0.10.0](https://github.com/ckw1206/tollgate/compare/v0.9.0...v0.10.0) (2026-12-25)


### Features

* **console:** owner, key and model filters on Recent requests ([#89](https://github.com/ckw1206/tollgate/issues/89)) ([128e457](https://github.com/ckw1206/tollgate/commit/128e45752c387f504923aa5229e4110abf9ded3e))
* **console:** time zone preference, defaulting to the browser's zone ([#91](https://github.com/ckw1206/tollgate/issues/91)) ([3dbdba9](https://github.com/ckw1206/tollgate/commit/3dbdba96d6e9a50659b1dd6d0da55b17d74a2e37))

## [0.9.0](https://github.com/ckw1206/tollgate/compare/v0.8.0...v0.9.0) (2026-12-19)


### Features

* **api:** serve the gateway routes without the /v1 prefix too ([5dc8482](https://github.com/ckw1206/tollgate/commit/5dc8482976d6023e1e1324e785632e9afd148636))
* **console:** clearer dashboard, Top models opens on Trend + Tokens ([924c7ce](https://github.com/ckw1206/tollgate/commit/924c7cec0b4519120092f79c9384984871eccdbc))
* **users:** enable/disable users, delete pending sign-ups ([#79](https://github.com/ckw1206/tollgate/issues/79)) ([3e6348e](https://github.com/ckw1206/tollgate/commit/3e6348ef9696a06d0ef81f901521517886e3fbeb))


### Fixes

* **api:** bound max_tokens and make reservation math overflow-safe ([#81](https://github.com/ckw1206/tollgate/issues/81)) ([271e227](https://github.com/ckw1206/tollgate/commit/271e227b8e129a13315d0ce8ec589c3a53ad53d9))
* exact billing for cut and lost responses, session and invite revocation ([#84](https://github.com/ckw1206/tollgate/issues/84)) ([3dd3830](https://github.com/ckw1206/tollgate/commit/3dd383079a063da23df8c813d1eca90c817458c0))
* harden sign-in throttle, request parsing and stream billing ([#83](https://github.com/ckw1206/tollgate/issues/83)) ([da2f287](https://github.com/ckw1206/tollgate/commit/da2f28792b440bb88ebb2f21b013bf0ae3172247))
* **security:** generic upstream errors, Google sign-in PKCE and setup guard ([#82](https://github.com/ckw1206/tollgate/issues/82)) ([9929d02](https://github.com/ckw1206/tollgate/commit/9929d020ba1445352b80502d03f05ef713176831))

## [0.8.0](https://github.com/ckw1206/tollgate/compare/v0.7.0...v0.8.0) (2026-12-19)


### Features

* **users:** show sign-in method and let admins unlink Google ([#77](https://github.com/ckw1206/tollgate/issues/77)) ([4940c6f](https://github.com/ckw1206/tollgate/commit/4940c6fad2dd5cde531d7db579b21f186c3832f0))

## [0.7.0](https://github.com/ckw1206/tollgate/compare/v0.6.0...v0.7.0) (2026-12-19)


### Features

* **auth:** Google sign-in, pending approval, and password-confirmed linking ([5df635e](https://github.com/ckw1206/tollgate/commit/5df635e78621511d5caa9ebcf20aee4372114965))


### Dependencies

* **deps:** bump the go group with 2 updates ([f3b80e9](https://github.com/ckw1206/tollgate/commit/f3b80e9810bbf130143583e814872f67edcb5432))
* **deps:** bump the npm group in /web with 3 updates ([c9d7328](https://github.com/ckw1206/tollgate/commit/c9d732810af854654dcf19c15f99544151bc1912))

## [0.6.0](https://github.com/ckw1206/tollgate/compare/v0.5.0...v0.6.0) (2026-12-10)


### Features

* **keys:** status filter and soft delete for API keys ([#72](https://github.com/ckw1206/tollgate/issues/72)) ([825a07b](https://github.com/ckw1206/tollgate/commit/825a07baa148c80a896be768cc6a701c76c81082))


### Dependencies

* **compose:** run the released GHCR image; build locally via the dev overlay ([#65](https://github.com/ckw1206/tollgate/issues/65)) ([1110222](https://github.com/ckw1206/tollgate/commit/1110222c2a63d0230618ba181c4059de1f1611ab))
* **deps:** bump the go group across 1 directory with 6 updates ([83d7f39](https://github.com/ckw1206/tollgate/commit/83d7f39fd4ab6829dbf01bdbc878b35f00e10c3c))
* **deps:** bump the npm group across 1 directory with 2 updates ([#52](https://github.com/ckw1206/tollgate/issues/52)) ([8dd8bd5](https://github.com/ckw1206/tollgate/commit/8dd8bd5b11c79a2a73aa86535e891f5e663cd9a0))
* **deps:** bump the npm group across 1 directory with 8 updates ([50e2f6b](https://github.com/ckw1206/tollgate/commit/50e2f6b6c8a4274ed15f0a6d7ffdf9f6d190476c))

## [0.5.0](https://github.com/ckw1206/tollgate/compare/v0.4.0...v0.5.0) (2026-11-05)


### Features

* **budget:** keep hourly spend totals past spend_logs retention ([#62](https://github.com/ckw1206/tollgate/issues/62)) ([d85fe45](https://github.com/ckw1206/tollgate/commit/d85fe4534d05553e107a512eb75a3e6ba0a4388b)), closes [#26](https://github.com/ckw1206/tollgate/issues/26)
* **budget:** server-wide global spend cap ([#63](https://github.com/ckw1206/tollgate/issues/63)) ([85e3163](https://github.com/ckw1206/tollgate/commit/85e316364810dbce863fbf16b4333577061bee98)), closes [#31](https://github.com/ckw1206/tollgate/issues/31)
* **console:** show budget usage % and next reset on Keys and Groups ([#60](https://github.com/ckw1206/tollgate/issues/60)) ([794857e](https://github.com/ckw1206/tollgate/commit/794857e8339a1799fa4fe108f79c1fb0bd0b9042)), closes [#25](https://github.com/ckw1206/tollgate/issues/25)


### Fixes

* **budget:** reschedule daily/monthly resets when the timezone changes ([#61](https://github.com/ckw1206/tollgate/issues/61)) ([e9fbf44](https://github.com/ckw1206/tollgate/commit/e9fbf44cbf9438e0584496a339ed45ad62cc3237)), closes [#27](https://github.com/ckw1206/tollgate/issues/27)
* **chat:** send SSE keepalives while a stream is silent ([#58](https://github.com/ckw1206/tollgate/issues/58)) ([6b1b033](https://github.com/ckw1206/tollgate/commit/6b1b0333c5b98ec5612c7c108ff381e00e28a35f))

## [0.4.0](https://github.com/ckw1206/tollgate/compare/v0.3.1...v0.4.0) (2026-11-04)


### Features

* **console:** expandable request rows; show 499 as a warning ([#56](https://github.com/ckw1206/tollgate/issues/56)) ([b74eae2](https://github.com/ckw1206/tollgate/commit/b74eae26e3e628f946765d9a049dd50769190102))


### Fixes

* **api:** correct reservation accounting found in review ([851775c](https://github.com/ckw1206/tollgate/commit/851775c1ddeae35474a704b252dd8f109b0e6585))
* **api:** count in-flight requests against budgets and TPM ([227a958](https://github.com/ckw1206/tollgate/commit/227a958e13e9bb0984ea9db904314beede815ebb)), closes [#23](https://github.com/ckw1206/tollgate/issues/23) [#28](https://github.com/ckw1206/tollgate/issues/28)
* **api:** count in-flight requests against budgets and TPM ([#23](https://github.com/ckw1206/tollgate/issues/23), [#28](https://github.com/ckw1206/tollgate/issues/28)) ([9200dcb](https://github.com/ckw1206/tollgate/commit/9200dcb9e7067a5d1ed145d65e2feea86b612e75))
* **chat:** cancel upstream on client disconnect for $0 models ([fe997f5](https://github.com/ckw1206/tollgate/commit/fe997f548e06718b127f61f416bda010c42b3cb7))
* **chat:** cancel upstream on client disconnect for $0 models ([#53](https://github.com/ckw1206/tollgate/issues/53)) ([fe997f5](https://github.com/ckw1206/tollgate/commit/fe997f548e06718b127f61f416bda010c42b3cb7))

## [0.3.1](https://github.com/ckw1206/tollgate/compare/v0.3.0...v0.3.1) (2026-10-24)


### Fixes

* **console:** verify model context_window against the upstream limit ([cb015af](https://github.com/ckw1206/tollgate/commit/cb015af127c57c6aa7c936dddeca671ebceb306c))
* **console:** verify model context_window against the upstream limit ([804141f](https://github.com/ckw1206/tollgate/commit/804141f939cd15ee6622983a0c55279c3d3c1acd))
* **web:** make the npm group bump type-check under TS 7 and Recharts 3 ([c9d6bfe](https://github.com/ckw1206/tollgate/commit/c9d6bfecfdf3d9ee614161893f9fe314b15ee9c9))


### Dependencies

* **deps:** bump docker/build-push-action from 6 to 7 ([1613522](https://github.com/ckw1206/tollgate/commit/161352273d4ce3b934f54c58407ce11a65724712))
* **deps:** bump docker/build-push-action from 6 to 7 ([13bb581](https://github.com/ckw1206/tollgate/commit/13bb5815fa66db50157456f75e425defe9151891))
* **deps:** bump the npm group in /web with 9 updates ([3200b8e](https://github.com/ckw1206/tollgate/commit/3200b8e476630771a48e131af2ae0601d3559448))
* **deps:** bump the npm group in /web with 9 updates ([4d52b54](https://github.com/ckw1206/tollgate/commit/4d52b5447fa757340f240fea4099abcdc8c2778f))

## [0.3.0](https://github.com/ckw1206/tollgate/compare/v0.2.0...v0.3.0) (2026-10-19)


### Features

* **budget:** real budget system — window correctness fixes + 80%/100% webhook ([#36](https://github.com/ckw1206/tollgate/issues/36)) ([927fb4a](https://github.com/ckw1206/tollgate/commit/927fb4aa268b67b1d9c4839c9735f0895461cefe))
* **console:** create users directly, consolidated edit, model access dropdowns ([b99da24](https://github.com/ckw1206/tollgate/commit/b99da24dbbe2d9252b916b19b3003d23f337407b))
* **console:** model access tab — per-group MultiSelect rows replacing the checkbox grid ([97d2406](https://github.com/ckw1206/tollgate/commit/97d2406e8057ce2d11357d5279c66dbd0442d720))
* **console:** POST /users account creation + password reset in UserUpdate ([9c4f83f](https://github.com/ckw1206/tollgate/commit/9c4f83ff2e565b1fe9a2a69fccd671eafeeea922))
* **console:** user management UI — create dialog, consolidated edit dialog, simplified users table ([5e431bd](https://github.com/ckw1206/tollgate/commit/5e431bd897bfad819a3137f4cbca4093a417604a))
* optional model context_window, exposed in /v1/models ([ebb5199](https://github.com/ckw1206/tollgate/commit/ebb51999096ee37e4c6108f3a9d905e04930e5d1))
* **usage:** admin global dashboard — per-user/group boards, per-user Top models, token units, unified time range ([#37](https://github.com/ckw1206/tollgate/issues/37)) ([7da10d8](https://github.com/ckw1206/tollgate/commit/7da10d8d05a6d9f9891b2dc9f27cd4be82442cb1))
* **web:** ModelPicker — portaled allowed-models cell on the access tab; revert Table scrollX ([58e670a](https://github.com/ckw1206/tollgate/commit/58e670a5b3edf4b23d8f289d4995c2aa2dc1116f))
* **web:** pure model picker logic — state, diff, footer text and provider groups ([af9f953](https://github.com/ckw1206/tollgate/commit/af9f953923078eea81cfb00afea97c34405beeee))


### Fixes

* **console:** reject unknown group_id on user update ([0e7e9f4](https://github.com/ckw1206/tollgate/commit/0e7e9f4aec92d4ee8e1a9190ee6bd2c8997c1f86))
* **console:** user management follow-ups — group validation + save-body tests ([e62eb7d](https://github.com/ckw1206/tollgate/commit/e62eb7d4c0a7155f58ee66cab66c162b44107028))
* **providers:** retry upstream POST on a stale keep-alive connection ([6d37f74](https://github.com/ckw1206/tollgate/commit/6d37f74884f54fb9880352d89aa11b849436a6db))
* **providers:** retry upstream POST on a stale keep-alive connection ([#35](https://github.com/ckw1206/tollgate/issues/35)) ([089d968](https://github.com/ckw1206/tollgate/commit/089d968bf1ba0384c3fb695e8abdeedfbd023a74))
* **web:** guard Escape while disable-confirm is open; fix stale comment ([55b0c3d](https://github.com/ckw1206/tollgate/commit/55b0c3d8770da1cb198e32d7a1d90d2446ae02b6))
* **web:** let the access table stop clipping the MultiSelect popover ([ce4f856](https://github.com/ckw1206/tollgate/commit/ce4f856888b5e257d972d05331ebf96bb6abb7d9))
* **web:** measure ModelPicker popover height before flipping up ([7851ae7](https://github.com/ckw1206/tollgate/commit/7851ae7b514aeca0eb120da4578045b179fece28))
* **web:** truncate allowed-models column, reword users models cell, clear hidden extras ([35f67e4](https://github.com/ckw1206/tollgate/commit/35f67e43557acc038c2d4d0a2d601feab7f7887f))

## [0.2.0](https://github.com/ckw1206/tollgate/compare/v0.1.0...v0.2.0) (2026-10-14)


### ⚠ BREAKING CHANGES

* **api:** a model's credential endpoint now wins over its own api_base, and models without a credential require an api_base; migration 007 copies unambiguous endpoints onto credentials (check before upgrading: docs/operations.md)

### Features

* **api:** a model's credential endpoint now wins over its own api_base, and models without a credential require an api_base; migration 007 copies unambiguous endpoints onto credentials (check before upgrading: docs/operations.md) ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **api:** GET /console/api/v1/spend/requests and GET /spend?group_by=model,day ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** audit log Rows per page (25/50/100/200); GET /audit caps limit at 200 ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** clean landing page at /welcome, with Sign in and first-run Setup moved to their own page; signed-out / goes to /welcome ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** dashboard range (Today, 7/30/90 days, custom) kept in the URL and applied to every panel ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** Model access grid that saves on click with Undo, Allowed models on groups, Extra models per user, and a "Your access" column on Models for members and viewers ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** six-item nav with page tabs (Models · Credentials; Users · Groups · Invites · Model access); old /users, /groups, /invites and /credentials redirect ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* **console:** Top models Bars | Trend view, and Recent requests with Owner, API key and Show 10/25/50/100 ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))
* model access per group plus per-user extra grants; the gateway refuses other models with 403 model_not_allowed and /v1/models lists only allowed ones (migration 008) ([ead27f8](https://github.com/ckw1206/tollgate/commit/ead27f8c623e7361bc05bc719a6f4314d514fe2a))


### Dependencies

* **deps:** bump Docker base images and GitHub Actions ([#18](https://github.com/ckw1206/tollgate/issues/18)) ([6d071cd](https://github.com/ckw1206/tollgate/commit/6d071cd9c48890951e8daa12a3e7e46a430ab82f))
