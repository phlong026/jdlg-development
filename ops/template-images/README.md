# 模板广场公开图片的离线编码和边缘交付

这是供已批准的公开图片使用的独立静态节点。构建只读本地文件，不连接 COS、不更新模板、不修改 DNS。小程序的首屏调度可单独工作。仅部署小程序不会让线上图片自动获得这里的编码、缓存或 HTTP/2 收益。

## 构建一份不可覆盖的版本

在本目录使用 Python 3.9 及以上、FFmpeg 和支持 `-strict -maxscans` 的 libjpeg-turbo jpegtran。均在离线构建机运行。构建需要以下文件。

* `catalog.json` 是不含凭据的公开 `GET /api/v1/miniprogram/templates` 成功响应。用刚从可信接口获取、写入不超过 90 秒的原始快照，不能通过修改时间来延长有效期。只取 `published`、`square`、`is_free=true` 且价格为 0 的模板。只选其中原已公开的缩略图和相册原图。
* `approved.json` 是本次可作为公共静态副本交付的精确 URL 到源文件小写 SHA-256 的映射。由素材负责人按可公开范围单独选定，不能仅凭外链可访问判断。未入选条目不输出。禁止加入有撤回时限要求、带授权、签名或按用户控制的资源。
* `objects/` 下的普通文件以源摘要命名，无扩展名。每个审批项只读一次，构建时复核摘要。源尺寸限制为每边 16,384、总像素 16,777,216、文件 32 MiB。调度用缩略图宽度不能超过 480。只接受限定目录、文件名和格式，详见 [build.py](build.py)。选中的路径、摘要、类型或解码有误时整个构建失败。

```sh
python3 -B -m unittest -v test_encode test_build
python3 -B build.py catalog.json approved.json objects release-001
```

`manifest.json` 记录逐图的尺寸、原件和展示文件摘要、解码摘要和传输量。`paths.conf` 只列入选路径的精确匹配项。不同版本应使用新目录。发布时只读挂载完整版本，保留前一版做回退。

## 更新公开范围

`grants.conf` 只放行当前清单和审批都存在、文件摘要不变的路径。每 100 秒是一个时间段，按 [Nginx $msec](https://nginx.org/en/docs/http/ngx_http_core_module.html#var_msec) 使用当前和接下来两个时间段。新目录观测后最久五分钟即在源节点失效，无需定时器删文件。失效和未选中均返回 404。准确的系统时钟是前提。

运行方需每分钟获取覆盖全部已批准路径的最新公开目录和审批信息，在构建机执行如下命令。它只原子替换授权路径清单，不重复编码。目录只读挂载给服务进程，发布者在挂载源目录更新。未出现在本次快照的条目自动撤出。增加新资源或改动原文件需重新构建。若撤回全部审批，使用空 JSON 对象。

```sh
python3 -B build.py --refresh catalog.json approved.json objects release-001
docker exec "$cid" nginx -t && docker exec "$cid" nginx -s reload
```

该同步流程尚未接入生产。接入前必须验证分流规则在节点超时、404 或故障时回到当前受权的原 COS 路由，并禁止缓存错误状态。无法做到时保持原域名直连。不要用故障回退绕过原有权限。日志只记录响应状态、协议、耗时、字节数和表示类别。

## 各层行为

- JPEG 对既有量化系数重新编制霍夫曼码。复核确定性 JPEG 码流、APP/COM 元数据与 FFmpeg 原生像素。含 MPF 或尾部数据的文件保留原件。默认采用顺序编码。单文件诊断可用 `python3 -B encode.py input.jpg diagnostic.jpg --progressive`，渐进式只用于实验，解码时间可能增加。
- PNG 只重新压缩 IDAT 内的过滤数据，保留其余块，核验 CRC、原始扫描行和像素。不处理动画。两种格式都只保留更小且等价的候选，否则使用原件。
- 只在能再省至少 512 字节且至少 2% 时离线写 gzip 旁文件并回验。普通实拍 JPEG 通常不满足条件。边缘节点用 [gzip_static](https://nginx.org/en/docs/http/ngx_http_gzip_static_module.html) 根据请求协商，不需要每次现压。Range 使用未做 HTTP 压缩的对应表示。
- 只有明确携带 [Sec-Fetch-Dest](https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Sec-Fetch-Dest) 为 `image` 的请求使用展示文件。该头描述请求用途，不能作为鉴权依据。未携带或其他取值的请求均返回源文件，包含只带 `Accept: image/*` 的下载和断点续传。应用不伪造这个头。若微信不发送这个头，编码变小的收益不会自动生效。节点使用 [HTTP/2](https://nginx.org/en/docs/http/ngx_http_v2_module.html) 与连接复用，保留 HTTP/1.1 回退。实际微信请求头、协议和冷开耗时需要真机核实。

## 独立节点联调

本地示例使用已有 Docker 镜像。将仅供本地测试、具有正确 DNS 名称的短期 TLS 证书和对应密钥放在工作区之外的 `CERT_DIR`，不要将密钥放入图片版本或提交到仓库。生产证书由实际入口管理。

```sh
cid=$(docker run -d --rm -p 127.0.0.1::8443 \
  -v "$CERT_DIR:/etc/nginx/certs:ro" \
  -v "$PWD/nginx.conf:/etc/nginx/nginx.conf:ro" \
  -v "$PWD/template-object.conf:/etc/nginx/template-object.conf:ro" \
  -v "$PWD/release-001:/srv/templates:ro" nginx:1.28-alpine)
docker exec "$cid" nginx -t
port=$(docker port "$cid" 8443/tcp | cut -d: -f2)
python3 -B check_edge.py release-001 "$CERT_DIR/server.crt" "$port"
docker stop "$cid"
```

检查脚本依赖支持 HTTP/2 的 curl，固定连接回环地址并验证证书。覆盖原件、展示、协商、ETag、304、206、非清单地址、签名和认证请求。示例证书文件名为 `server.crt` 和 `server.key`。

## CDN 接入和撤回

此节点只服务白名单，不能将整站 DNS 直接指向它。生产当前域名的实际指向须在变更前复查。[腾讯云 CDN 接入 COS 说明](https://cloud.tencent.com/document/product/228/38088) 涉及独立的源站、证书和 CNAME 配置。生产接入需另行授权。

1. 仅将清单内、无查询串、无认证、无 Cookie 的精确公开 GET/HEAD 请求分流到该节点。其余请求保留现有 COS 和授权路径。边缘节点不做代理兜底。发布前验证未知路径、带签名、私有和下载请求不会进入公开缓存。不能满足精确分流的入口保持原状。
2. 前置缓存须在查缓存前执行这些限制，转发真实 Sec-Fetch-Dest、Accept-Encoding、Range、Host 和条件请求头，保留源站的 Vary、ETag 和编码。按原始路径和表示分键，Range 绕过共享缓存。无法隔离变体时关闭前置共享缓存。禁用图片自动转码和二次压缩，避免改变像素。不要将合成图的 gzip 节省率套用于真实相片。
3. 浏览器有效期 30 秒、共享缓存 60 秒，过期必须复验。不假设 40 位文件名就是内容摘要，不设永久缓存。源节点在本次目录观测后 200 至 300 秒内自动拒绝未续期的路径，已缓存的响应仍可存活至其 TTL。接入前必须建立下架、转付费、换图时的同步撤销流程。先停该路径的分流，再撤下节点副本、清除所有变体缓存并核验。对要求立即撤销的资源始终使用原有动态鉴权链。
4. 灰度前用独立客户端分别验证源文件、两种编码及两种协议，检查首次和二次响应头、下载原件摘要、像素一致性、错误与超时比例。分开记录边缘冷回源、命中和手机冷开。退回时先切回原 COS 路由，清除已分发的各表示，停用候选节点。原件和业务数据不变。
