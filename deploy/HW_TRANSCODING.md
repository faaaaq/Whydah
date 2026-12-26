# Hardware-accelerated transcoding

Whydah ships a pinned FFmpeg 8.1 shared build (the exact upstream snapshot is named in `Dockerfile`) with **VAAPI, QSV, NVENC, CUDA, AMF and Vulkan**
support. The image does not transcode media by itself yet; this page covers the runtime pieces needed
when that feature lands or when you use `ffmpeg` inside the container.

## What is in the image

| Vendor | Encoders | Runtime included |
| --- | --- | --- |
| Intel iGPU | `h264_qsv`, `hevc_qsv`, `av1_qsv`, `*_vaapi` | Yes: `libva2`, `libvpl2`, `libmfx1`, `intel-media-va-driver`, `vainfo` |
| AMD GPU | `h264_vaapi`, `hevc_vaapi`, `av1_vaapi` | Opt-in: `--build-arg WHYDAH_AMD_VAAPI=1` (adds Mesa, ~180 MB) |
| NVIDIA GPU | `h264_nvenc`, `hevc_nvenc`, `av1_nvenc`, CUDA/CUVID | No image packages; use the host NVIDIA Container Toolkit |

Audio transcoding, including music to Opus, is CPU-only (`libopus`) and does not need these devices.

## Intel or AMD

Pass the render device and the host's `render` group into the container:

```bash
docker run -d --name whydah \
  --device /dev/dri:/dev/dri \
  --group-add "$(getent group render | cut -d: -f3)" \
  ... \
  faaaq/whydah:1.2.0
```

Compose equivalent:

```yaml
services:
  whydah:
    devices:
      - /dev/dri:/dev/dri
    group_add:
      - "${RENDER_GID:-989}"
```

`RENDER_GID` is the host group that owns `/dev/dri/renderD128` (`getent group render`). The app runs
as uid 1000, so it needs that group to open the render node.

For AMD, the published image does not include Mesa. Build locally with:

```bash
docker build --build-arg WHYDAH_AMD_VAAPI=1 --target full -t whydah:amd .
```

Verify inside the container:

```bash
docker exec whydah vainfo --display drm --device /dev/dri/renderD128
docker exec whydah ffmpeg -hide_banner -hwaccels
docker exec whydah ffmpeg -hide_banner -encoders | grep -E 'vaapi|qsv'
```

On a VM or host without GPU passthrough, `/dev/dri/renderD128` may not exist, and `vainfo` will
report that it cannot open the device. That is a host/VM configuration issue, not a missing Whydah
package.

## NVIDIA

Install the [NVIDIA Container Toolkit](https://docs.nvidia.com/datacenter/cloud-native/container-toolkit/latest/install-guide.html)
on the host, then expose the GPU:

```bash
docker run -d --name whydah --gpus all \
  -e NVIDIA_DRIVER_CAPABILITIES=all \
  ... \
  faaaq/whydah:1.2.0
```

Compose:

```yaml
services:
  whydah:
    gpus: all
    environment:
      NVIDIA_DRIVER_CAPABILITIES: all
```

The toolkit mounts the host driver libraries into the container; no NVIDIA driver is installed in the
image. Verify:

```bash
docker exec whydah ffmpeg -hide_banner -encoders | grep nvenc
```

## Choosing an encoder

- Intel: prefer `h264_qsv` / `hevc_qsv` / `av1_qsv`; fall back to `*_vaapi`.
- AMD: `h264_vaapi` / `hevc_vaapi` / `av1_vaapi` with `-vaapi_device /dev/dri/renderD128`.
- NVIDIA: `h264_nvenc` / `hevc_nvenc` / `av1_nvenc`.

Hardware encoders trade some quality-per-bitrate for speed. Keep CPU encoding as an option for
archival or quality-sensitive jobs.
