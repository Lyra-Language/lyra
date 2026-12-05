// `bindings.gpu`'s C half: a renderer for `ui`'s display list over SDL3's GPU API. Lyra hands
// it a frame as instances — one per shape, glyph, shadow or picture, 20 float4s each (layout
// below, and `ui.gpu`'s `instance`) — and a list of commands that draw runs of them and push
// and pop layers; this file owns the device, the pipelines, the textures and the passes.
//
// The shaders are `shaders/`'s GLSL, compiled by tools/shaders.sh into shaders.h as SPIR-V
// (Vulkan) and Metal Shading Language; the device takes whichever its driver does. Where there
// is neither, `lyra_gpu_create` answers NULL and `ui.gpu` falls back to SDL's 2D renderer.
// Each fragment computes what it covers from the shape's
// signed distance (per-corner radii, a one-pixel soft edge), so a rounded corner, a border,
// a clip and a shadow are exact at any scale; a shadow is the analytic Gaussian of a rounded
// box (Evan Wallace's erf method). A frame is drawn into a scene texture and blitted to the
// window, so a backdrop can sample what is behind it and a test can read the frame back.
//
// One device draws every window of a program: the first is the one it was created for, and
// each other is claimed (`lyra_gpu_claim`) for a swapchain of its own. The pipelines and the
// textures are the device's, drawn in any window; the scene, the layers and the blur's
// textures are a window's (`struct Targets`), swapped in while its frame is drawn.

#include <SDL3/SDL.h>
#include <math.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "shaders.h"

enum { FLOATS_PER_INSTANCE = 80 };
enum { CMD_DRAW = 1, CMD_PUSH_LAYER = 2, CMD_POP_LAYER = 3, CMD_BACKDROP = 4 };
enum { CMD_WORDS = 6 };
enum { MAX_LAYERS = 16 };


struct Texture {
    SDL_GPUTexture *texture;
    SDL_GPUSampler *sampler;
    int width, height;
};

// What a frame of one window draws into besides its swapchain, at its size.
struct Targets {
    SDL_Window *window;
    SDL_GPUTexture *scene;
    SDL_GPUTexture *layers[MAX_LAYERS];
    SDL_GPUTexture *half_a, *half_b;
    int width, height;
};

typedef struct LyraGpu {
    SDL_GPUDevice *device;
    SDL_Window *window;
    SDL_GPUPresentMode mode;
    // The other windows claimed, each with its targets while it is not being drawn.
    struct Targets *others;
    int other_count, other_cap;
    SDL_GPUGraphicsPipeline *quads;
    SDL_GPUGraphicsPipeline *blur;
    SDL_GPUSampler *linear, *nearest, *clamped;
    SDL_GPUTextureFormat format;
    struct Texture *textures;
    int64_t texture_count, texture_cap;
    SDL_GPUTexture *white;
    SDL_GPUBuffer *instances;
    uint32_t instance_bytes;
    SDL_GPUTransferBuffer *staging;
    uint32_t staging_bytes;
    // The scene, the layers being drawn, and the half-size textures blurring happens in.
    SDL_GPUTexture *scene;
    SDL_GPUTexture *layers[MAX_LAYERS];
    SDL_GPUTexture *half_a, *half_b;
    int width, height;
    // The last frame, read back on request.
    bool keep;
    uint32_t *kept;
    int kept_w, kept_h;
} LyraGpu;

static SDL_GPUTexture *make_target(LyraGpu *g, int w, int h) {
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D,
        .format = g->format,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER | SDL_GPU_TEXTUREUSAGE_COLOR_TARGET,
        .width = (Uint32)(w > 0 ? w : 1),
        .height = (Uint32)(h > 0 ? h : 1),
        .layer_count_or_depth = 1,
        .num_levels = 1,
    };
    return SDL_CreateGPUTexture(g->device, &info);
}

// `s` in the form the device takes — SPIR-V where it can, else MSL — binding what shaders.h
// says it does.
static SDL_GPUShader *shader(LyraGpu *g, const struct LyraShader *s, SDL_GPUShaderStage stage) {
    bool spirv = (SDL_GetGPUShaderFormats(g->device) & SDL_GPU_SHADERFORMAT_SPIRV) != 0;
    SDL_GPUShaderCreateInfo info = {
        .code_size = spirv ? s->spirv_size : strlen(s->msl),
        .code = spirv ? s->spirv : (const Uint8 *)s->msl,
        .entrypoint = spirv ? "main" : s->msl_entry,
        .format = spirv ? SDL_GPU_SHADERFORMAT_SPIRV : SDL_GPU_SHADERFORMAT_MSL,
        .stage = stage,
        .num_samplers = s->samplers,
        .num_storage_textures = s->storage_textures,
        .num_storage_buffers = s->storage_buffers,
        .num_uniform_buffers = s->uniform_buffers,
    };
    return SDL_CreateGPUShader(g->device, &info);
}

static SDL_GPUGraphicsPipeline *pipeline(LyraGpu *g, SDL_GPUShader *vs, SDL_GPUShader *fs, bool blend) {
    SDL_GPUColorTargetDescription target = {
        .format = g->format,
        .blend_state = {
            .enable_blend = blend,
            .src_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE,
            .dst_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA,
            .color_blend_op = SDL_GPU_BLENDOP_ADD,
            .src_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE,
            .dst_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA,
            .alpha_blend_op = SDL_GPU_BLENDOP_ADD,
        },
    };
    SDL_GPUGraphicsPipelineCreateInfo info = {
        .vertex_shader = vs,
        .fragment_shader = fs,
        .primitive_type = SDL_GPU_PRIMITIVETYPE_TRIANGLELIST,
        .target_info = { .color_target_descriptions = &target, .num_color_targets = 1 },
    };
    return SDL_CreateGPUGraphicsPipeline(g->device, &info);
}

static SDL_GPUSampler *sampler(LyraGpu *g, SDL_GPUFilter filter) {
    SDL_GPUSamplerCreateInfo info = {
        .min_filter = filter,
        .mag_filter = filter,
        .mipmap_mode = SDL_GPU_SAMPLERMIPMAPMODE_NEAREST,
        .address_mode_u = SDL_GPU_SAMPLERADDRESSMODE_CLAMP_TO_EDGE,
        .address_mode_v = SDL_GPU_SAMPLERADDRESSMODE_CLAMP_TO_EDGE,
        .address_mode_w = SDL_GPU_SAMPLERADDRESSMODE_CLAMP_TO_EDGE,
    };
    return SDL_CreateGPUSampler(g->device, &info);
}

// Copy `bytes` into `texture`'s region through the staging buffer, in a copy pass of `cmd`.
static bool upload_region(LyraGpu *g, SDL_GPUCommandBuffer *cmd, SDL_GPUTexture *texture, int x, int y,
                          int w, int h, const uint8_t *bytes) {
    Uint32 size = (Uint32)(w * h * 4);
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = size };
    SDL_GPUTransferBuffer *tb = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    if (!tb) return false;
    void *map = SDL_MapGPUTransferBuffer(g->device, tb, false);
    memcpy(map, bytes, size);
    SDL_UnmapGPUTransferBuffer(g->device, tb);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureTransferInfo src = { .transfer_buffer = tb, .pixels_per_row = (Uint32)w };
    SDL_GPUTextureRegion dst = { .texture = texture, .x = (Uint32)x, .y = (Uint32)y, .w = (Uint32)w, .h = (Uint32)h, .d = 1 };
    SDL_UploadToGPUTexture(copy, &src, &dst, false);
    SDL_EndGPUCopyPass(copy);
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
    return true;
}

// `argb` (0xAARRGGBB, `w` × `h`) as RGBA bytes.
static uint8_t *rgba_of(const uint32_t *argb, int64_t count) {
    uint8_t *out = SDL_malloc((size_t)count * 4);
    for (int64_t i = 0; i < count; i++) {
        uint32_t p = argb[i];
        out[i * 4 + 0] = (uint8_t)(p >> 16);
        out[i * 4 + 1] = (uint8_t)(p >> 8);
        out[i * 4 + 2] = (uint8_t)p;
        out[i * 4 + 3] = (uint8_t)(p >> 24);
    }
    return out;
}

// window.m's: the window's Metal layers keep a frame at their top-left while a resize waits
// (window_other.c's does nothing).
void lyra_gpu_pin_contents(SDL_Window *window);

// The shader formats offered to SDL, which picks its first driver taking one: on macOS MSL
// alone — SDL tries Vulkan before Metal, and a Mac with the Vulkan SDK would be drawn through
// MoltenVK — unless SDL_GPU_DRIVER asks for Vulkan; elsewhere SPIR-V.
static SDL_GPUShaderFormat offered_formats(void) {
#ifdef __APPLE__
    const char *driver = getenv("SDL_GPU_DRIVER");
    if (driver && strcmp(driver, "vulkan") == 0) return SDL_GPU_SHADERFORMAT_SPIRV;
    return SDL_GPU_SHADERFORMAT_MSL;
#else
    return SDL_GPU_SHADERFORMAT_SPIRV;
#endif
}

LyraGpu *lyra_gpu_create(SDL_Window *window) {
    if (getenv("LYRA_UI_RENDERER") && strcmp(getenv("LYRA_UI_RENDERER"), "sdl") == 0) return NULL;
    SDL_GPUDevice *device = SDL_CreateGPUDevice(offered_formats(), false, NULL);
    if (!device) return NULL;
    if (!SDL_ClaimWindowForGPUDevice(device, window)) {
        SDL_DestroyGPUDevice(device);
        return NULL;
    }
    // The claim makes the window's Metal layer, after the platform pinned what it had: pinned
    // again, or a resize shows the last frame stretched to the window's new size until the next
    // is drawn (window.m).
    lyra_gpu_pin_contents(window);
    LyraGpu *g = SDL_calloc(1, sizeof *g);
    g->device = device;
    g->window = window;
    g->format = SDL_GetGPUSwapchainTextureFormat(device, window);
    // LYRA_UI_NOVSYNC presents as soon as a frame is drawn — for measuring what a frame costs,
    // not for showing one.
    SDL_GPUPresentMode mode = SDL_GPU_PRESENTMODE_VSYNC;
    if (getenv("LYRA_UI_NOVSYNC")) {
        if (SDL_WindowSupportsGPUPresentMode(device, window, SDL_GPU_PRESENTMODE_IMMEDIATE)) mode = SDL_GPU_PRESENTMODE_IMMEDIATE;
        else if (SDL_WindowSupportsGPUPresentMode(device, window, SDL_GPU_PRESENTMODE_MAILBOX)) mode = SDL_GPU_PRESENTMODE_MAILBOX;
    }
    SDL_SetGPUSwapchainParameters(device, window, SDL_GPU_SWAPCHAINCOMPOSITION_SDR, mode);
    g->mode = mode;
    SDL_GPUShader *qv = shader(g, &quad_vert, SDL_GPU_SHADERSTAGE_VERTEX);
    SDL_GPUShader *qf = shader(g, &quad_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    SDL_GPUShader *bv = shader(g, &full_vert, SDL_GPU_SHADERSTAGE_VERTEX);
    SDL_GPUShader *bf = shader(g, &blur_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    if (qv && qf) g->quads = pipeline(g, qv, qf, true);
    if (bv && bf) g->blur = pipeline(g, bv, bf, false);
    if (qv) SDL_ReleaseGPUShader(device, qv);
    if (qf) SDL_ReleaseGPUShader(device, qf);
    if (bv) SDL_ReleaseGPUShader(device, bv);
    if (bf) SDL_ReleaseGPUShader(device, bf);
    if (!g->quads || !g->blur) {
        SDL_Log("ui.gpu: %s", SDL_GetError());
        SDL_ReleaseWindowFromGPUDevice(device, window);
        SDL_DestroyGPUDevice(device);
        SDL_free(g);
        return NULL;
    }
    g->linear = sampler(g, SDL_GPU_FILTER_LINEAR);
    g->nearest = sampler(g, SDL_GPU_FILTER_NEAREST);
    // A white texel, for the instances that sample nothing.
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D,
        .format = SDL_GPU_TEXTUREFORMAT_R8G8B8A8_UNORM,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER,
        .width = 1, .height = 1, .layer_count_or_depth = 1, .num_levels = 1,
    };
    g->white = SDL_CreateGPUTexture(device, &info);
    uint8_t white[4] = { 255, 255, 255, 255 };
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(device);
    upload_region(g, cmd, g->white, 0, 0, 1, 1, white);
    SDL_SubmitGPUCommandBuffer(cmd);
    return g;
}

static void release_targets(LyraGpu *g) {
    if (g->scene) SDL_ReleaseGPUTexture(g->device, g->scene);
    if (g->half_a) SDL_ReleaseGPUTexture(g->device, g->half_a);
    if (g->half_b) SDL_ReleaseGPUTexture(g->device, g->half_b);
    for (int i = 0; i < MAX_LAYERS; i++)
        if (g->layers[i]) SDL_ReleaseGPUTexture(g->device, g->layers[i]);
    g->scene = g->half_a = g->half_b = NULL;
    memset(g->layers, 0, sizeof g->layers);
}

// The targets of `t` let go.
static void release_window_targets(LyraGpu *g, struct Targets *t) {
    if (t->scene) SDL_ReleaseGPUTexture(g->device, t->scene);
    if (t->half_a) SDL_ReleaseGPUTexture(g->device, t->half_a);
    if (t->half_b) SDL_ReleaseGPUTexture(g->device, t->half_b);
    for (int i = 0; i < MAX_LAYERS; i++)
        if (t->layers[i]) SDL_ReleaseGPUTexture(g->device, t->layers[i]);
    memset(t, 0, sizeof *t);
}

void lyra_gpu_destroy(LyraGpu *g) {
    if (!g) return;
    SDL_WaitForGPUIdle(g->device);
    for (int i = 0; i < g->other_count; i++) {
        SDL_Window *w = g->others[i].window;
        release_window_targets(g, &g->others[i]);
        SDL_ReleaseWindowFromGPUDevice(g->device, w);
    }
    SDL_free(g->others);
    release_targets(g);
    for (int64_t i = 0; i < g->texture_count; i++) {
        if (g->textures[i].texture) SDL_ReleaseGPUTexture(g->device, g->textures[i].texture);
    }
    SDL_free(g->textures);
    if (g->white) SDL_ReleaseGPUTexture(g->device, g->white);
    if (g->instances) SDL_ReleaseGPUBuffer(g->device, g->instances);
    if (g->staging) SDL_ReleaseGPUTransferBuffer(g->device, g->staging);
    SDL_ReleaseGPUSampler(g->device, g->linear);
    SDL_ReleaseGPUSampler(g->device, g->nearest);
    SDL_ReleaseGPUGraphicsPipeline(g->device, g->quads);
    SDL_ReleaseGPUGraphicsPipeline(g->device, g->blur);
    SDL_ReleaseWindowFromGPUDevice(g->device, g->window);
    SDL_DestroyGPUDevice(g->device);
    SDL_free(g->kept);
    SDL_free(g);
}

int64_t lyra_gpu_upload(LyraGpu *g, int64_t w, int64_t h, const uint32_t *argb, bool pixelated) {
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D,
        .format = SDL_GPU_TEXTUREFORMAT_R8G8B8A8_UNORM,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER,
        .width = (Uint32)w, .height = (Uint32)h, .layer_count_or_depth = 1, .num_levels = 1,
    };
    SDL_GPUTexture *t = SDL_CreateGPUTexture(g->device, &info);
    if (!t) return -1;
    uint8_t *bytes = rgba_of(argb, w * h);
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    upload_region(g, cmd, t, 0, 0, (int)w, (int)h, bytes);
    SDL_SubmitGPUCommandBuffer(cmd);
    SDL_free(bytes);
    struct Texture made = { t, pixelated ? g->nearest : g->linear, (int)w, (int)h };
    // A released texture's place first, so a picture changed often does not grow the table.
    for (int64_t i = 0; i < g->texture_count; i++) {
        if (!g->textures[i].texture) {
            g->textures[i] = made;
            return i;
        }
    }
    if (g->texture_count == g->texture_cap) {
        g->texture_cap = g->texture_cap ? g->texture_cap * 2 : 8;
        g->textures = SDL_realloc(g->textures, (size_t)g->texture_cap * sizeof *g->textures);
    }
    g->textures[g->texture_count] = made;
    return g->texture_count++;
}

// Texture `id` let go, its place free for the next upload; false where it is none. The GPU
// keeps it until the frames drawing from it are done (SDL's deferred release).
bool lyra_gpu_release(LyraGpu *g, int64_t id) {
    if (id < 0 || id >= g->texture_count || !g->textures[id].texture) return false;
    SDL_ReleaseGPUTexture(g->device, g->textures[id].texture);
    g->textures[id] = (struct Texture){ 0 };
    return true;
}

bool lyra_gpu_update(LyraGpu *g, int64_t id, int64_t x, int64_t y, int64_t w, int64_t h, const uint32_t *argb) {
    if (id < 0 || id >= g->texture_count || !g->textures[id].texture || w <= 0 || h <= 0) return false;
    uint8_t *bytes = rgba_of(argb, w * h);
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    bool ok = upload_region(g, cmd, g->textures[id].texture, (int)x, (int)y, (int)w, (int)h, bytes);
    SDL_SubmitGPUCommandBuffer(cmd);
    SDL_free(bytes);
    return ok;
}

// A texture's size in texels, for the uv of a quad drawn from it.
bool lyra_gpu_texture_size(LyraGpu *g, int64_t id, int64_t *w, int64_t *h) {
    if (id < 0 || id >= g->texture_count || !g->textures[id].texture) return false;
    *w = g->textures[id].width;
    *h = g->textures[id].height;
    return true;
}

static SDL_GPURenderPass *begin(SDL_GPUCommandBuffer *cmd, SDL_GPUTexture *target, bool clear, SDL_FColor color) {
    SDL_GPUColorTargetInfo info = {
        .texture = target,
        .clear_color = color,
        .load_op = clear ? SDL_GPU_LOADOP_CLEAR : SDL_GPU_LOADOP_LOAD,
        .store_op = SDL_GPU_STOREOP_STORE,
    };
    return SDL_BeginGPURenderPass(cmd, &info, 1, NULL);
}

// One pass of the blur: `from` drawn into `to`, blurred along `dir` by `sigma` texels.
static void blur_pass(LyraGpu *g, SDL_GPUCommandBuffer *cmd, SDL_GPUTexture *from, SDL_GPUTexture *to,
                      float dx, float dy, float sigma) {
    SDL_GPURenderPass *pass = begin(cmd, to, true, (SDL_FColor){ 0, 0, 0, 0 });
    SDL_BindGPUGraphicsPipeline(pass, g->blur);
    SDL_GPUTextureSamplerBinding b = { .texture = from, .sampler = g->linear };
    SDL_BindGPUFragmentSamplers(pass, 0, &b, 1);
    float u[4] = { dx, dy, sigma, 0 };
    SDL_PushGPUFragmentUniformData(cmd, 0, u, sizeof u);
    SDL_DrawGPUPrimitives(pass, 6, 1, 0, 0);
    SDL_EndGPURenderPass(pass);
}

// `source` blurred by `radius` pixels (CSS's: deviation half of it) into `half_a`, at half size.
static void blurred(LyraGpu *g, SDL_GPUCommandBuffer *cmd, SDL_GPUTexture *source, float radius) {
    float sigma = radius / 2.0f / 2.0f;
    blur_pass(g, cmd, source, g->half_a, 0, 0, 0);
    blur_pass(g, cmd, g->half_a, g->half_b, 1, 0, sigma);
    blur_pass(g, cmd, g->half_b, g->half_a, 0, 1, sigma);
}

static void ensure_targets(LyraGpu *g, int w, int h) {
    if (g->scene && g->width == w && g->height == h) return;
    release_targets(g);
    g->width = w;
    g->height = h;
    g->scene = make_target(g, w, h);
    g->half_a = make_target(g, (w + 1) / 2, (h + 1) / 2);
    g->half_b = make_target(g, (w + 1) / 2, (h + 1) / 2);
}

static bool ensure_buffers(LyraGpu *g, Uint32 bytes) {
    if (bytes == 0) bytes = 16;
    if (g->instance_bytes < bytes) {
        if (g->instances) SDL_ReleaseGPUBuffer(g->device, g->instances);
        Uint32 size = bytes * 2;
        SDL_GPUBufferCreateInfo binfo = { .usage = SDL_GPU_BUFFERUSAGE_GRAPHICS_STORAGE_READ, .size = size };
        g->instances = SDL_CreateGPUBuffer(g->device, &binfo);
        g->instance_bytes = g->instances ? size : 0;
    }
    if (g->staging_bytes < bytes) {
        if (g->staging) SDL_ReleaseGPUTransferBuffer(g->device, g->staging);
        Uint32 size = bytes * 2;
        SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = size };
        g->staging = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
        g->staging_bytes = g->staging ? size : 0;
    }
    return g->instances && g->staging;
}

// Draw a frame: clear to the background, run `commands` over `instances`, show it — and, if
// a read was asked for, keep its pixels. False if no frame could be drawn (a hidden window).
bool lyra_gpu_frame(LyraGpu *g, float r, float gr, float b, float a, const float *instances,
                    int64_t instance_count, const int64_t *commands, int64_t command_count) {
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    if (!cmd) return false;
    SDL_GPUTexture *swapchain = NULL;
    Uint32 sw = 0, sh = 0;
    if (!SDL_WaitAndAcquireGPUSwapchainTexture(cmd, g->window, &swapchain, &sw, &sh) || !swapchain) {
        SDL_CancelGPUCommandBuffer(cmd);
        return false;
    }
    ensure_targets(g, (int)sw, (int)sh);
    Uint32 bytes = (Uint32)(instance_count * FLOATS_PER_INSTANCE * sizeof(float));
    if (!ensure_buffers(g, bytes)) {
        SDL_CancelGPUCommandBuffer(cmd);
        return false;
    }
    if (bytes > 0) {
        void *map = SDL_MapGPUTransferBuffer(g->device, g->staging, true);
        memcpy(map, instances, bytes);
        SDL_UnmapGPUTransferBuffer(g->device, g->staging);
        SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
        SDL_GPUTransferBufferLocation src = { .transfer_buffer = g->staging };
        SDL_GPUBufferRegion dst = { .buffer = g->instances, .size = bytes };
        SDL_UploadToGPUBuffer(copy, &src, &dst, true);
        SDL_EndGPUCopyPass(copy);
    }
    SDL_GPUTexture *stack[MAX_LAYERS + 1];
    int depth = 0;
    stack[0] = g->scene;
    SDL_FColor clear = { r, gr, b, a };
    SDL_GPURenderPass *pass = begin(cmd, g->scene, true, clear);
    float frame[4] = { (float)sw, (float)sh, 0, 0 };
    for (int64_t k = 0; k < command_count; k++) {
        const int64_t *c = commands + k * CMD_WORDS;
        if (c[0] == CMD_DRAW || c[0] == CMD_BACKDROP) {
            SDL_GPUTexture *tex = g->white;
            SDL_GPUSampler *smp = g->linear;
            if (c[0] == CMD_BACKDROP) {
                // What is drawn so far, blurred, under the instance's shape.
                SDL_EndGPURenderPass(pass);
                blurred(g, cmd, stack[depth], (float)c[2] / 100.0f);
                pass = begin(cmd, stack[depth], false, clear);
                tex = g->half_a;
            } else if (c[1] >= 0 && c[1] < g->texture_count) {
                tex = g->textures[c[1]].texture;
                smp = g->textures[c[1]].sampler;
            }
            SDL_BindGPUGraphicsPipeline(pass, g->quads);
            SDL_BindGPUVertexStorageBuffers(pass, 0, &g->instances, 1);
            SDL_BindGPUFragmentStorageBuffers(pass, 0, &g->instances, 1);
            SDL_GPUTextureSamplerBinding binding = { .texture = tex, .sampler = smp };
            SDL_BindGPUFragmentSamplers(pass, 0, &binding, 1);
            int64_t first = c[0] == CMD_BACKDROP ? c[1] : c[2];
            int64_t count = c[0] == CMD_BACKDROP ? 1 : c[3];
            frame[2] = (float)first;
            SDL_PushGPUVertexUniformData(cmd, 0, frame, sizeof frame);
            SDL_DrawGPUPrimitives(pass, 6, (Uint32)count, 0, 0);
        } else if (c[0] == CMD_PUSH_LAYER && depth < MAX_LAYERS) {
            SDL_EndGPURenderPass(pass);
            depth++;
            if (!g->layers[depth - 1]) g->layers[depth - 1] = make_target(g, (int)sw, (int)sh);
            stack[depth] = g->layers[depth - 1];
            pass = begin(cmd, stack[depth], true, (SDL_FColor){ 0, 0, 0, 0 });
        } else if (c[0] == CMD_POP_LAYER && depth > 0) {
            // The layer, blurred, put down with the instance that follows in the commands'
            // operand: a quad sampling it (kind 6) over its rectangle.
            SDL_EndGPURenderPass(pass);
            blurred(g, cmd, stack[depth], (float)c[2] / 100.0f);
            depth--;
            pass = begin(cmd, stack[depth], false, clear);
            SDL_BindGPUGraphicsPipeline(pass, g->quads);
            SDL_BindGPUVertexStorageBuffers(pass, 0, &g->instances, 1);
            SDL_BindGPUFragmentStorageBuffers(pass, 0, &g->instances, 1);
            SDL_GPUTextureSamplerBinding binding = { .texture = g->half_a, .sampler = g->linear };
            SDL_BindGPUFragmentSamplers(pass, 0, &binding, 1);
            frame[2] = (float)c[1];
            SDL_PushGPUVertexUniformData(cmd, 0, frame, sizeof frame);
            SDL_DrawGPUPrimitives(pass, 6, 1, 0, 0);
        }
    }
    SDL_EndGPURenderPass(pass);
    SDL_GPUBlitInfo blit = {
        .source = { .texture = g->scene, .w = sw, .h = sh },
        .destination = { .texture = swapchain, .w = sw, .h = sh },
        .load_op = SDL_GPU_LOADOP_DONT_CARE,
        .filter = SDL_GPU_FILTER_NEAREST,
    };
    SDL_BlitGPUTexture(cmd, &blit);
    if (!g->keep) return SDL_SubmitGPUCommandBuffer(cmd);
    // Read the scene back.
    Uint32 size = sw * sh * 4;
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_DOWNLOAD, .size = size };
    SDL_GPUTransferBuffer *down = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureRegion src = { .texture = g->scene, .w = sw, .h = sh, .d = 1 };
    SDL_GPUTextureTransferInfo dst = { .transfer_buffer = down, .pixels_per_row = sw };
    SDL_DownloadFromGPUTexture(copy, &src, &dst);
    SDL_EndGPUCopyPass(copy);
    SDL_GPUFence *fence = SDL_SubmitGPUCommandBufferAndAcquireFence(cmd);
    if (fence) {
        SDL_WaitForGPUFences(g->device, true, &fence, 1);
        SDL_ReleaseGPUFence(g->device, fence);
    }
    const uint8_t *px = SDL_MapGPUTransferBuffer(g->device, down, false);
    SDL_free(g->kept);
    g->kept = SDL_malloc(size);
    bool bgra = g->format == SDL_GPU_TEXTUREFORMAT_B8G8R8A8_UNORM || g->format == SDL_GPU_TEXTUREFORMAT_B8G8R8A8_UNORM_SRGB;
    for (Uint32 i = 0; i < sw * sh; i++) {
        uint8_t c0 = px[i * 4], c1 = px[i * 4 + 1], c2 = px[i * 4 + 2], c3 = px[i * 4 + 3];
        uint8_t rr = bgra ? c2 : c0, bb = bgra ? c0 : c2;
        g->kept[i] = ((uint32_t)c3 << 24) | ((uint32_t)rr << 16) | ((uint32_t)c1 << 8) | bb;
    }
    SDL_UnmapGPUTransferBuffer(g->device, down);
    SDL_ReleaseGPUTransferBuffer(g->device, down);
    g->kept_w = (int)sw;
    g->kept_h = (int)sh;
    return true;
}

// Another window drawn by the device: claimed for a swapchain of its own, its layer pinned as
// the first window's is. False where it cannot be, or its swapchain's format is not the one
// the pipelines were made for.
bool lyra_gpu_claim(LyraGpu *g, SDL_Window *window) {
    if (window == g->window) return true;
    for (int i = 0; i < g->other_count; i++)
        if (g->others[i].window == window) return true;
    if (!SDL_ClaimWindowForGPUDevice(g->device, window)) return false;
    lyra_gpu_pin_contents(window);
    if (SDL_GetGPUSwapchainTextureFormat(g->device, window) != g->format) {
        SDL_ReleaseWindowFromGPUDevice(g->device, window);
        return false;
    }
    SDL_SetGPUSwapchainParameters(g->device, window, SDL_GPU_SWAPCHAINCOMPOSITION_SDR, g->mode);
    if (g->other_count == g->other_cap) {
        g->other_cap = g->other_cap ? g->other_cap * 2 : 4;
        g->others = SDL_realloc(g->others, (size_t)g->other_cap * sizeof *g->others);
    }
    memset(&g->others[g->other_count], 0, sizeof *g->others);
    g->others[g->other_count++].window = window;
    return true;
}

// A window `lyra_gpu_claim` claimed let go, with its targets — before it closes.
void lyra_gpu_unclaim(LyraGpu *g, SDL_Window *window) {
    for (int i = 0; i < g->other_count; i++) {
        if (g->others[i].window != window) continue;
        SDL_WaitForGPUIdle(g->device);
        release_window_targets(g, &g->others[i]);
        SDL_ReleaseWindowFromGPUDevice(g->device, window);
        g->others[i] = g->others[--g->other_count];
        return;
    }
}

// `lyra_gpu_frame` in `window` — the first window, or one claimed: its targets swapped in
// while its frame is drawn. False for a window not claimed.
bool lyra_gpu_frame_in(LyraGpu *g, SDL_Window *window, float r, float gr, float b, float a,
                       const float *instances, int64_t instance_count, const int64_t *commands,
                       int64_t command_count) {
    if (window == g->window)
        return lyra_gpu_frame(g, r, gr, b, a, instances, instance_count, commands, command_count);
    struct Targets *t = NULL;
    for (int i = 0; i < g->other_count; i++)
        if (g->others[i].window == window) t = &g->others[i];
    if (!t) return false;
    struct Targets first = { g->window, g->scene, { 0 }, g->half_a, g->half_b, g->width, g->height };
    memcpy(first.layers, g->layers, sizeof g->layers);
    g->window = t->window;
    g->scene = t->scene;
    memcpy(g->layers, t->layers, sizeof g->layers);
    g->half_a = t->half_a;
    g->half_b = t->half_b;
    g->width = t->width;
    g->height = t->height;
    bool drawn = lyra_gpu_frame(g, r, gr, b, a, instances, instance_count, commands, command_count);
    t->scene = g->scene;
    memcpy(t->layers, g->layers, sizeof g->layers);
    t->half_a = g->half_a;
    t->half_b = g->half_b;
    t->width = g->width;
    t->height = g->height;
    g->window = first.window;
    g->scene = first.scene;
    memcpy(g->layers, first.layers, sizeof g->layers);
    g->half_a = first.half_a;
    g->half_b = first.half_b;
    g->width = first.width;
    g->height = first.height;
    return drawn;
}

// Keep the next frames' pixels for `lyra_gpu_read`, or stop.
void lyra_gpu_keep_frames(LyraGpu *g, bool keep) { g->keep = keep; }

// The last frame kept, 0xAARRGGBB, into `out` (`cap` pixels); its size, or false for none.
bool lyra_gpu_read(LyraGpu *g, uint32_t *out, int64_t cap, int64_t *w, int64_t *h) {
    if (!g->kept) return false;
    *w = g->kept_w;
    *h = g->kept_h;
    int64_t n = (int64_t)g->kept_w * g->kept_h;
    if (n > cap) n = cap;
    memcpy(out, g->kept, (size_t)n * 4);
    return true;
}
