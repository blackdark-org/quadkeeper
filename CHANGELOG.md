# Changelog

## [0.4.1](https://github.com/blackdark-org/quadkeeper/compare/v0.4.0...v0.4.1) (2027-01-01)


### Bug Fixes

* report a failed fetch when there is no local copy ([#75](https://github.com/blackdark-org/quadkeeper/issues/75)) (@BlackDark) ([85e96cf](https://github.com/blackdark-org/quadkeeper/commit/85e96cf61687ebd839386035317e0d150e1b6cc4ebebb564591fda829b0050d7))

## [0.4.0](https://github.com/blackdark-org/quadkeeper/compare/v0.3.2...v0.4.0) (2026-12-30)


### Features

* show the last run and the last commit seen in status (@BlackDark) ([0ff8de7](https://github.com/blackdark-org/quadkeeper/commit/0ff8de773126600f440e0b9d9ffa7e65e9674e4204bfad6e36911175533b659a)), refs [#63](https://github.com/blackdark-org/quadkeeper/issues/63)


### Bug Fixes

* report the commit and fetch result of a failed run (@BlackDark) ([12af175](https://github.com/blackdark-org/quadkeeper/commit/12af1754b29a3516ea3fde8858c988303d5389d3540f263d977bfccd25d74488)), refs [#63](https://github.com/blackdark-org/quadkeeper/issues/63)

## [0.3.2](https://github.com/blackdark-org/quadkeeper/compare/v0.3.1...v0.3.2) (2026-12-29)


### Bug Fixes

* accept Podman secrets of others with spaces in their names (@BlackDark) ([0490918](https://github.com/blackdark-org/quadkeeper/commit/04909185c99f9ec4831283b52f44f7fe9515b62592cc0237e837092d983882e7))
* accept volumes on Podman 6 (@BlackDark) ([9a8c95d](https://github.com/blackdark-org/quadkeeper/commit/9a8c95d9c5fad3a95b02149595ff62f2a0935941d79081d484bdbc496bf093fe)), refs [#5](https://github.com/blackdark-org/quadkeeper/issues/5)
* close directories that existed before the first run to other users (@BlackDark) ([fc4b89d](https://github.com/blackdark-org/quadkeeper/commit/fc4b89d2d243e258e3bfcd72f6b6dd3af30cfffeb38fc747dc6148166e6c08f5))
* delete staging files of a killed run at the start of the next one (@BlackDark) ([2258caa](https://github.com/blackdark-org/quadkeeper/commit/2258caab15c190316d58972e8bc7ad83074b00507f6a5cc9cd0c2dc07f37e8bd))
* expand %h in the download options of .image files (@BlackDark) ([e7dd824](https://github.com/blackdark-org/quadkeeper/commit/e7dd82401843c499c353b13c00515961b9ef8b882bfee7a654d96575d5682296))
* keep file changes inside the component's directory (@BlackDark) ([d18ede1](https://github.com/blackdark-org/quadkeeper/commit/d18ede1d3c75108add1f669db29b2b01b8eb333e31839e1e716df4a4f3a5bc95))
* keep secret values out of errors about templates and SOPS files (@BlackDark) ([2889670](https://github.com/blackdark-org/quadkeeper/commit/288967081f47e163e097e655410e7276cdecd163691a52018b77cc57d3ffe200))
* keep units with an [Install] section enabled (@BlackDark) ([d2905f1](https://github.com/blackdark-org/quadkeeper/commit/d2905f170a08e46e4e9d570ca07108701b860282b0f0d47396e9f9b785010095))
* let one component's error or changed file type not stop the others (@BlackDark) ([a7f25ca](https://github.com/blackdark-org/quadkeeper/commit/a7f25ca6023ab5ac8c7d3f517ac559fe3fa9fdde861f6c5c9c1e6b252949a35d))
* refuse every repository address that can contain a credential (@BlackDark) ([117ce42](https://github.com/blackdark-org/quadkeeper/commit/117ce428080b7803dd4800a8e24b93318273349f953c27593e72ea14a40326bf))
* refuse Quadlet files with a path as the name of their service (@BlackDark) ([93cdae4](https://github.com/blackdark-org/quadkeeper/commit/93cdae44cb903a3da78791772736167e37b429bd06321c765ca52f2aa8567e37))
* report a component name that history does not know (@BlackDark) ([55912b9](https://github.com/blackdark-org/quadkeeper/commit/55912b99a04f82c741cbadfa995955b662e707adc87d8371820447adc893f25e))
* restart services after changes to files they name with %h or a leading - (@BlackDark) ([d3c3439](https://github.com/blackdark-org/quadkeeper/commit/d3c3439a847ad2d15d1088f906c06a7bf65ae2a7e412b04823008030ef0083d6))
* use the download options of every container that shares an image (@BlackDark) ([5b8a38d](https://github.com/blackdark-org/quadkeeper/commit/5b8a38d7df5055f0ec594e99dd44ecd662ffb7d8845954df1598f35ae6dea676))

## [0.3.1](https://github.com/blackdark-org/quadkeeper/compare/v0.3.0...v0.3.1) (2026-12-29)


### Bug Fixes

* point out unit files that are not managed (@BlackDark) ([7ca5e9a](https://github.com/blackdark-org/quadkeeper/commit/7ca5e9a7e7b92d6f4714e9de5ce69406b671f2463b4d4520f718a7efd16634af))
* update and check services that a socket starts (@BlackDark) ([45e8f7e](https://github.com/blackdark-org/quadkeeper/commit/45e8f7ef004258d3777839d0479d26b2f1131f8e244ec68e6b5457c2895049dc))

## [0.3.0](https://github.com/blackdark-org/quadkeeper/compare/v0.2.0...v0.3.0) (2026-12-28)


### Features

* add a Grafana dashboard and alert rules ([#34](https://github.com/blackdark-org/quadkeeper/issues/34)) (@BlackDark) ([839e922](https://github.com/blackdark-org/quadkeeper/commit/839e922e2712a698ed8537f20fd101b0e3b553c037cd93904a852f907fbced0d))
* make notifications easier to read ([#33](https://github.com/blackdark-org/quadkeeper/issues/33)) (@BlackDark) ([032c60b](https://github.com/blackdark-org/quadkeeper/commit/032c60bbd1cc4f249acec3d20cc0a5495ebfe7a98508cf0bb4386dff02110e75))


### Bug Fixes

* let containers read config directories despite a strict umask ([#31](https://github.com/blackdark-org/quadkeeper/issues/31)) (@BlackDark) ([e9a4f34](https://github.com/blackdark-org/quadkeeper/commit/e9a4f34b1a44f66c7be6a5f83aa25c5e007a6ce440a6ab38576ca2cbc0888f21))

## [0.2.0](https://github.com/blackdark-org/quadkeeper/compare/v0.1.1...v0.2.0) (2026-12-28)


### Features

* accept networks and volumes that others installed (@BlackDark) ([1c86e4c](https://github.com/blackdark-org/quadkeeper/commit/1c86e4c9babb9dab8cf454dc226976795eec3fad275c7c58b341919753829ba4)), refs [#11](https://github.com/blackdark-org/quadkeeper/issues/11)


### Bug Fixes

* install units that start a script of their own component (@BlackDark) ([095370b](https://github.com/blackdark-org/quadkeeper/commit/095370bab5eb8342e47132e847591e539cf0693c113bf8c2b790d94054525d57)), refs [#11](https://github.com/blackdark-org/quadkeeper/issues/11)

## [0.1.1](https://github.com/blackdark-org/quadkeeper/compare/v0.1.0...v0.1.1) (2026-12-28)


### Bug Fixes

* publish binaries again after the Fedora test image vanished (@BlackDark) ([0bb9e59](https://github.com/blackdark-org/quadkeeper/commit/0bb9e5935949e2ba8dd7b42d6df4bb4c931d441bb47a267f21784c7e3a2b0707))

## 0.1.0 (2026-12-28)


### Features

* fetch from a remote repository and respect dependencies (@BlackDark) ([d218429](https://github.com/blackdark-org/quadkeeper/commit/d218429b51b92f9771fe44fac726e9f1f3474207f392a25426718300fad6732d)), refs [#8](https://github.com/blackdark-org/quadkeeper/issues/8)
* install, update and remove components from a local Git repository (@BlackDark) ([298da25](https://github.com/blackdark-org/quadkeeper/commit/298da25359663b16b2676553edc6d6fa1a9cc91989f027d032c1b1dc5a6bb062)), refs [#2](https://github.com/blackdark-org/quadkeeper/issues/2)
* recreate changed networks and protect old images from pruning (@BlackDark) ([3e6cf47](https://github.com/blackdark-org/quadkeeper/commit/3e6cf47dd83eb6e42795ec2feca119dc8be81d7092c7a22b726202512c3e34cd)), refs [#10](https://github.com/blackdark-org/quadkeeper/issues/10)
* report changes through Apprise, metrics, a history and the journal (@BlackDark) ([7118c8b](https://github.com/blackdark-org/quadkeeper/commit/7118c8bca346ce38636280667960a7c3c497af89bc7057cdcbecda0a81b0648f)), refs [#9](https://github.com/blackdark-org/quadkeeper/issues/9)
* roll back failed updates and recover from interruptions (@BlackDark) ([97aa91a](https://github.com/blackdark-org/quadkeeper/commit/97aa91a165c65222d9df2fa856eb94796eaa5402f547ecfcd894e4d00d79b3e8)), refs [#3](https://github.com/blackdark-org/quadkeeper/issues/3) [#4](https://github.com/blackdark-org/quadkeeper/issues/4)
* support several hosts, templates, values and SOPS secrets (@BlackDark) ([5699b52](https://github.com/blackdark-org/quadkeeper/commit/5699b52d578f33e8f3c8c8224e2a65b2aeb97fc781718282b08e0f7c713a63c1)), refs [#7](https://github.com/blackdark-org/quadkeeper/issues/7)


### Bug Fixes

* count a rollback as one when Git has a newer version already (@BlackDark) ([818e6db](https://github.com/blackdark-org/quadkeeper/commit/818e6dbf5db16166404770acc7209c2d97f84292e07cb7d3f632d436c9c6a73f))
* **deps:** update libraries that SOPS brings along [SECURITY] (@BlackDark) ([1489186](https://github.com/blackdark-org/quadkeeper/commit/1489186702273055dc758eefdb015fea6918c0af918ff322300e87916bf5a2e7))
* **deps:** update module google.golang.org/grpc to v1.83.2 [security] ([@renovate](https://github.com/renovate)[bot]) ([9c7a79a](https://github.com/blackdark-org/quadkeeper/commit/9c7a79a7b52effa2b5079803abcfa6034ff5711d1bc2879912328607df86579e))
* do not blame a version when the run is told to stop (@BlackDark) ([bd90f77](https://github.com/blackdark-org/quadkeeper/commit/bd90f77d30482d599c570dc24d87cbc7a21d04176d5408d661fa2b6eb0d901dc))
* do not take interrupted starts for failures (@BlackDark) ([f993cc4](https://github.com/blackdark-org/quadkeeper/commit/f993cc466470fc3239cbe211f3bb54b0084637d0025b9bfca9f7347a2404053f))
* do not wait forever for podman and systemctl (@BlackDark) ([cbb1f6a](https://github.com/blackdark-org/quadkeeper/commit/cbb1f6af4eb9f2dea5b95362e0c4c269bf9f33b51514607311b79a830c32402b))
* refuse a repository whose top directories are links (@BlackDark) ([ba65b8c](https://github.com/blackdark-org/quadkeeper/commit/ba65b8ce825a25241fbbbeac7da66066fd191f2942319c4fc04d3cc78bfd225c))
* refuse component names that lead out of their directory (@BlackDark) ([afa9cf3](https://github.com/blackdark-org/quadkeeper/commit/afa9cf3bb69904befebd1104be5295c6055477d0af792951d834d001176aaa64))
* refuse Quadlet drop-ins for units of other components (@BlackDark) ([9d16a8e](https://github.com/blackdark-org/quadkeeper/commit/9d16a8ebebeaa673ee4c9f189c781af8eeb775b5179f36ba6ddaf2ab4193dc53))
* restart containers when the digest in their .image file changes (@BlackDark) ([0401341](https://github.com/blackdark-org/quadkeeper/commit/040134123f5534c33702591254188f19c636d0fa81ddb0ccea5e9ccf889d3cdc))
* say that a component does not work instead of calling it ready (@BlackDark) ([2ec2a22](https://github.com/blackdark-org/quadkeeper/commit/2ec2a22cc3d69f1e2c7d86f9118fd404a4880592f1d5daaedf7ff8731411bc6d))
* stop containers that name a changed network as Podman does (@BlackDark) ([9ea609a](https://github.com/blackdark-org/quadkeeper/commit/9ea609a2f110f60f4fafc78c8899171b7acc93f2ab632bd51b79be539d4b55fc))
* stop crashing services before systemd reloads (@BlackDark) ([a3679f8](https://github.com/blackdark-org/quadkeeper/commit/a3679f8431ec90af8e6c908b2d54e400df6de70ec8c62eb829791a97b3b30c41))
