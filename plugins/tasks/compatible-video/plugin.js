const MINIMAX_MODELS = [
  "minimax-h3-origin-standard",
  "minimax-h3-origin-quality",
  "minimax-h3-origin-fast",
  "minimax-h3-origin-enhanced",
  "minimax-h3-cinematic-standard",
  "minimax-h3-cinematic-quality",
  "minimax-h3-cinematic-fast",
];
const RESOLUTIONS = ["480p", "512p", "720p", "768p", "1080p", "1440p", "2k", "4k"];
const DURATION_FIELDS = ["seconds", "duration", "duration_seconds", "durationSeconds"];
// Match the task host's MaxTaskDurationSeconds for request and response facts.
const MAX_SECONDS = 3600;
const SECONDS_FIELD = {
  type: "number",
  unit: "second",
  description: { en: "Video generation unit price", zh: "视频生成单价" },
};
const RESOLUTION_DESCRIPTION = { en: "Output video resolution", zh: "输出视频分辨率" };

export const meta = {
  apiVersion: 1,
  key: "compatible-video",
  name: "OpenAI-Compatible Video",
  icon: "text:V",
  description: { en: "Video generation through a compatible gateway", zh: "通过兼容网关生成视频" },
  version: "1.0.0",
  author: { name: "QuantumNous" },
  models: MINIMAX_MODELS.concat(["muse-video", "seedance2.5-V"]),
  fetchMode: "per_task",
  upstreams: ["vendor", "new_api"],
  protocols: ["openai_video"],
  usageSchema: {
    seconds: SECONDS_FIELD,
    resolution: { enum: RESOLUTIONS, description: RESOLUTION_DESCRIPTION },
  },
  usageProfiles: [
    {
      models: MINIMAX_MODELS,
      schema: { seconds: SECONDS_FIELD, resolution: { enum: ["768p"], description: RESOLUTION_DESCRIPTION } },
      examples: [5, 10, 15].map((seconds) => ({ label: seconds + "s / 768p", facts: { seconds, resolution: "768p" } })),
    },
    {
      models: ["muse-video"],
      schema: { seconds: SECONDS_FIELD, resolution: { enum: ["720p"], description: RESOLUTION_DESCRIPTION } },
      examples: [10, 20, 30, 60].map((seconds) => ({ label: seconds + "s / 720p", facts: { seconds, resolution: "720p" } })),
    },
    {
      models: ["seedance2.5-V"],
      schema: { seconds: SECONDS_FIELD, resolution: { enum: ["720p"], description: RESOLUTION_DESCRIPTION } },
      examples: [{ label: "30s / 720p", facts: { seconds: 30, resolution: "720p" } }],
    },
  ],
};

function text(value) {
  return typeof value === "string" ? value.trim() : "";
}

function object(value) {
  return value && typeof value === "object" && !Array.isArray(value) ? value : {};
}

function number(value) {
  if (typeof value === "number") return value;
  if (typeof value === "string" && /^\d+(?:\.\d+)?$/.test(value.trim())) return Number(value);
  return NaN;
}

function resolution(value) {
  const label = String(value ?? "").trim().toLowerCase();
  const dimensions = /^(\d+)\s*[x×]\s*(\d+)$/.exec(label);
  if (dimensions) return resolution(Math.min(Number(dimensions[1]), Number(dimensions[2])));
  const normalized = label === "2160p" || label === "2160" ? "4k" : /^\d+$/.test(label) ? label + "p" : label;
  return RESOLUTIONS.includes(normalized) ? normalized : "";
}

function resolutionFromDimensions(fields) {
  const width = number(fields.width);
  const height = number(fields.height);
  return Number.isInteger(width) && Number.isInteger(height) ? resolution(Math.min(width, height)) : "";
}

function usageProfile(model, upstreamModel) {
  return meta.usageProfiles.find((profile) => profile.models.includes(upstreamModel)) || meta.usageProfiles.find((profile) => profile.models.includes(model));
}

function requestUsage(request, profile) {
  const durations = new Set();
  const resolutions = new Set();
  for (const value of [request.metadata, request.parameters]) {
    if (value !== undefined && object(value) !== value) throw new Error("metadata and parameters must be JSON objects");
  }
  for (const fields of [request, object(request.metadata), object(request.parameters)]) {
    for (const key of DURATION_FIELDS) {
      const value = fields[key];
      if (value === undefined) continue;
      const seconds = number(value);
      if (!Number.isInteger(seconds) || seconds < 1 || seconds > MAX_SECONDS) throw new Error("seconds must be an integer between 1 and 3600");
      durations.add(seconds);
    }
    for (const value of [fields.resolution, fields.size]) {
      if (value === undefined) continue;
      const tier = resolution(value);
      if (!tier) throw new Error("unsupported video resolution or size");
      resolutions.add(tier);
    }
    if (fields.width !== undefined || fields.height !== undefined) {
      const tier = resolutionFromDimensions(fields);
      if (!tier) throw new Error("unsupported video dimensions");
      resolutions.add(tier);
    }
    for (const count of [fields.n, fields.count, fields.video_count, fields.num_videos]) {
      if (count !== undefined && number(count) !== 1) throw new Error("only one video per request is supported");
    }
  }
  if (durations.size !== 1) throw new Error("provide one unambiguous video duration");
  if (resolutions.size !== 1) throw new Error("provide one unambiguous video resolution or size");
  const seconds = durations.values().next().value;
  const tier = resolutions.values().next().value;
  if (profile && !profile.schema.resolution.enum.includes(tier)) throw new Error("unsupported resolution for this model");
  return { seconds, resolution: tier };
}

// Accept a base origin, an API prefix ending in /v1, or a full creation URL.
function endpoints(baseUrl) {
  const base = baseUrl.replace(/\/+$/, "");
  if (base.endsWith("/v1/video/generations")) return { create: base, query: base, protocol: "new-api" };
  if (base.endsWith("/v1/videos/generations")) return { create: base, query: base.slice(0, -"/generations".length), protocol: "xai" };
  const videos = base.endsWith("/v1/videos") ? base : base + (base.endsWith("/v1") ? "/videos" : "/v1/videos");
  return { create: videos, query: videos, protocol: "openai" };
}

function taskIdentifier(data) {
  return text(data.id) || text(data.task_id) || text(data.request_id);
}

function payload(body) {
  let node = object(body);
  const layers = [];
  for (;;) {
    const { data, ...envelope } = node;
    const details = object(data);
    if (!Object.keys(details).length) break;
    layers.push({ ...envelope, ...details });
    node = object(details.data);
  }
  // Keep the outer task status and identifiers while exposing the provider payload.
  return layers.length ? Object.assign(Object.create(null), node, ...layers.reverse()) : node;
}

function resultURL(data) {
  return (
    [data.url, data.video_url, object(data.video).url, object(data.metadata).url, object(data.output).url]
      .map(text)
      .find((url) => /^https?:\/\//i.test(url)) || ""
  );
}

function parseStatus(data) {
  const statuses = {
    queued: "QUEUED",
    pending: "QUEUED",
    submitted: "QUEUED",
    running: "IN_PROGRESS",
    processing: "IN_PROGRESS",
    in_progress: "IN_PROGRESS",
    done: "SUCCESS",
    completed: "SUCCESS",
    succeeded: "SUCCESS",
    success: "SUCCESS",
    failed: "FAILURE",
    failure: "FAILURE",
    error: "FAILURE",
    canceled: "FAILURE",
    cancelled: "FAILURE",
    expired: "FAILURE",
  };
  const upstreamStatus = text(data.status).toLowerCase();
  const status = Object.prototype.hasOwnProperty.call(statuses, upstreamStatus) ? statuses[upstreamStatus] : "UNKNOWN";
  const result = { status };
  if (status === "FAILURE") result.reason = text(object(data.error).message) || text(data.fail_reason) || text(data.message) || "Video generation failed";
  if (status === "SUCCESS") result.progress = "100%";
  else {
    const progress = number(data.progress);
    if (progress >= 0 && progress <= 100) result.progress = progress + "%";
  }
  return result;
}

function completionUsage(data, profile) {
  const facts = {};
  const video = object(data.video);
  const seconds = [video.duration, video.seconds, data.seconds, data.duration, data.duration_seconds]
    .map(number)
    .find((value) => value >= 1 && value <= MAX_SECONDS);
  if (seconds !== undefined) facts.seconds = seconds;
  const tier =
    [video.resolution, video.size, data.resolution, data.size].map(resolution).find(Boolean) || resolutionFromDimensions(video) || resolutionFromDimensions(data);
  if (tier && (!profile || profile.schema.resolution.enum.includes(tier))) facts.resolution = tier;
  return facts;
}

export function buildSubmitRequest(ctx) {
  let body = Object.fromEntries(Object.entries(ctx.requestBody));
  const { seconds, resolution: tier } = requestUsage(body, usageProfile(ctx.model, ctx.upstreamModel));
  const { create: url, protocol } = endpoints(ctx.baseUrl);
  const sub2api = object(ctx.upstream).channelType === 59;
  body.model = ctx.upstreamModel || ctx.model;
  for (const key of DURATION_FIELDS) delete body[key];
  if (sub2api) {
    body = sub2apiVideoBody(body, seconds, tier);
  } else if (protocol === "new-api") {
    body.duration = seconds;
    body.seconds = String(seconds);
    body.metadata = { ...body.metadata, resolution: tier };
    delete body.resolution;
  } else {
    body.resolution = tier;
    if (protocol === "xai") {
      body.duration = seconds;
      delete body.size;
      delete body.width;
      delete body.height;
    } else {
      body.seconds = String(seconds);
    }
  }
  const headers = { Authorization: "Bearer " + ctx.apiKey };
  if ((ctx.files || []).length) {
    const parts = Object.keys(body).map((name) => ({ name, value: typeof body[name] === "object" ? JSON.stringify(body[name]) : String(body[name]) }));
    for (const file of ctx.files) {
      const name = sub2api && ["input_reference", "image", "images"].includes(file.field) ? "reference_images" : file.field;
      if (sub2api && !["reference_images", "reference_videos", "reference_audios"].includes(name)) throw new Error("unsupported video reference file field");
      parts.push({ name, fileRef: file.ref, filename: file.filename });
    }
    return { url, method: "POST", headers, bodyType: "multipart", parts };
  }
  headers["Content-Type"] = "application/json";
  return { url, method: "POST", headers, body };
}

function sub2apiVideoBody(request, seconds, tier) {
  // Sub2API rejects unknown fields. Convert gateway aliases before projecting
  // the provider's wire format, while requestUsage keeps billing facts intact.
  const metadata = object(request.metadata);
  const parameters = object(request.parameters);
  let size = text(request.size).toLowerCase().replace("×", "x").replace(/\s/g, "");
  if (!/^\d+x\d+$/.test(size)) {
    const width = number(request.width);
    const height = number(request.height);
    if (Number.isInteger(width) && Number.isInteger(height) && width > 0 && height > 0) {
      size = width + "x" + height;
    } else {
      const ratio = /^(\d+):(\d+)$/.exec(text(request.aspect_ratio) || text(metadata.aspect_ratio) || text(parameters.aspect_ratio));
      if (!ratio || Number(ratio[1]) <= 0 || Number(ratio[2]) <= 0) throw new Error("provide video dimensions or an aspect_ratio for Sub2API");
      const shortSide = tier === "4k" ? 2160 : tier === "2k" ? 2048 : Number(tier.slice(0, -1));
      const aspect = Number(ratio[1]) / Number(ratio[2]);
      const longSide = Math.round(shortSide * Math.max(aspect, 1 / aspect) / 2) * 2;
      if (!Number.isSafeInteger(longSide) || longSide < 1) throw new Error("invalid video aspect_ratio");
      size = aspect >= 1 ? longSide + "x" + shortSide : shortSide + "x" + longSide;
    }
  }
  // H3 的 16:9 画布按模型网格对齐，兼容旧版客户端按比例计算出的尺寸。
  if (/^minimax-h3(?:-|$)/i.test(request.model)) {
    if (size === "1366x768") size = "1344x768";
    else if (size === "768x1366") size = "768x1344";
  }
  const body = { model: request.model, prompt: request.prompt, seconds, size };
  for (const key of ["reference_images", "reference_videos", "reference_audios"]) {
    let value = request[key] ?? metadata[key] ?? parameters[key];
    if (key === "reference_images" && value === undefined) value = request.images ?? request.image ?? request.input_reference;
    if (value !== undefined) body[key] = Array.isArray(value) ? value : [value];
  }
  const disableFaceMask = request.disable_face_mask ?? metadata.disable_face_mask ?? parameters.disable_face_mask;
  if (disableFaceMask !== undefined) body.disable_face_mask = disableFaceMask;
  return body;
}

export function parseSubmitResponse(_ctx, response) {
  const root = object(response.body);
  const data = payload(root);
  const taskId = taskIdentifier(object(root.data)) || taskIdentifier(root);
  if (!taskId) throw new Error("upstream video task ID is missing");
  const result = parseStatus(data);
  const output = { taskId, taskData: data };
  if (result.status === "FAILURE" || result.status === "SUCCESS") output.immediate = result;
  return output;
}

export function buildQueryRequest(ctx) {
  return { url: endpoints(ctx.baseUrl).query + "/" + encodeURIComponent(ctx.taskId), method: "GET", headers: { Authorization: "Bearer " + ctx.apiKey } };
}

export function parseTaskResult(_ctx, body) {
  return parseStatus(payload(body));
}

export function extractUsage(ctx) {
  if (ctx.usagePurpose === "billing_ratios") return null;
  return requestUsage(ctx.requestBody, usageProfile(ctx.model, ctx.upstreamModel));
}

export function extractUsageOnComplete(ctx, result, body) {
  return result.status === "SUCCESS" ? completionUsage(payload(body), usageProfile(ctx.model, ctx.upstreamModel)) : {};
}

export function listArtifacts(task) {
  return task.status === "SUCCESS" ? [{ key: "video", type: "video" }] : [];
}

export function buildContentRequest(ctx) {
  if (ctx.artifactKey !== "video") throw new Error("artifact_not_found");
  const method = ctx.clientRequest.method;
  const url = resultURL(payload(ctx.data));
  const contentURL = endpoints(ctx.baseUrl).query + "/" + encodeURIComponent(ctx.upstreamTaskId) + "/content";
  if (url && url !== contentURL && !url.startsWith(contentURL + "?")) return { url, method, credentialless: true };
  return {
    url: url || contentURL,
    method,
    headers: { Authorization: "Bearer " + ctx.apiKey },
  };
}

export const protocols = {
  openai_video: {
    decodeRequest(ctx) {
      const body = ctx.body || {};
      let request;
      if (body.kind === "json" && body.value && object(body.value) === body.value) {
        request = Object.fromEntries(Object.entries(body.value));
      } else if (body.kind === "multipart") {
        request = Object.create(null);
        for (const [name, values] of Object.entries(body.fields || {})) {
          if (values.length !== 1) throw new Error(name + " must be provided once");
          const value = name === "metadata" || name === "parameters" ? JSON.parse(values[0]) : values[0];
          if ((name === "metadata" || name === "parameters") && object(value) !== value) throw new Error(name + " must be a JSON object");
          request[name] = value;
        }
      } else {
        throw new Error("JSON object or multipart body required");
      }
      if (!text(request.prompt)) throw new Error("prompt is required");
      const usage = requestUsage(request, usageProfile(ctx.model, ctx.upstreamModel));
      request.resolution = usage.resolution;
      for (const key of ["metadata", "parameters"]) {
        const fields = request[key];
        if (fields && fields.resolution !== undefined) request[key] = { ...fields, resolution: usage.resolution };
      }
      const hasReference = (body.files || []).length > 0 || request.input_reference || request.image;
      request.model = ctx.model;
      return { kind: "submit", model: ctx.model, action: hasReference ? "image_to_video" : "text_to_video", requestBody: request };
    },
    render(_ctx, task) {
      return completionUsage(payload(task.data));
    },
  },
};
