# Pinned Web Platform Tests

These fixtures come from [web-platform-tests at 5cd8e3fa](https://github.com/web-platform-tests/wpt/tree/5cd8e3fa0a6c4ca11fa565f7c0956802c8e0045d).

- `testharness.js` from `resources/`
- `rs-utils.js` from `streams/resources/`
- `constructor.any.js` and `default-reader.any.js` from `streams/readable-streams/`
- `url-searchparams.any.js` and `urlsearchparams-{delete,foreach,has,sort,stringifier}.any.js` from `url/`
- `urltestdata.json` contains the rows at zero-based indices 1, 2, 3, 7, 11, 16, 17, 21, 24, 27, 74, 78, 125, 138, 155, 230, 310, 776, 777, and 790 from `url/resources/urltestdata.json`

Run them from the pbssr Go module with `go test ./runtime -run TestWebPlatform -v`. The runner executes the upstream harness in a standalone runtime and checks each suite's test count and exact expected failures.
