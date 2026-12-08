// `bindings.gpu3d`'s C half: meshes drawn lit through SDL3's GPU API — Metal on macOS, Vulkan
// elsewhere — from shaders.h, which tools/shaders.sh compiles from shaders/ (one GLSL source, as
// SPIR-V and MSL). The Lyra side keeps the model: it uploads each primitive's vertices and
// each texture once, and hands a frame its draws — a matrix and a material each — in the order
// to draw them, opaque first and see-through after.
//
// A frame draws into a multisampled target with a depth buffer, resolves it into `scene`, and
// copies that to the swapchain (and back to the CPU while frames are kept, for a test). A frame
// lit by an environment map (`lyra_gpu3d_environment`) draws it behind the model first.
//
// Beside the colour, every draw writes its glow (mesh.frag's second target): the emission past
// what the screen shows. In a frame where some material can glow — its emissive factor times
// strength over 1 — the glow is blurred down a chain of smaller levels and back up (bloom) and
// added to the frame in `final`; any other frame is `scene` as before, bit for bit.
#include <SDL3/SDL.h>
#include <math.h>
#include <stdbool.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

#include "shaders.h"

static const float PI_F = 3.14159265f;

// What one vertex holds: position 3, normal 3, uv0 2, uv1 2, colour 4, joints 4, weights 4,
// tangent 4 (zero where the file gives none).
enum { VERTEX_FLOATS = 26 };
// One draw's floats: model matrix 16, normal matrix 16, material 200 (mesh.frag's block but the eye).
enum { DRAW_FLOATS = 232, MATERIAL_FLOATS = 200, MAX_LIGHTS = 8, LIGHT_FLOATS = 4 + MAX_LIGHTS * 16 };
// mesh.frag's `Lights`: the file's lights as the Lyra side gives them, then the environment's
// nine spherical harmonics (a vec4 each).
enum { SH_FLOATS = 36, LIGHT_BLOCK = LIGHT_FLOATS + SH_FLOATS };
// The levels an environment is prefiltered into: level k for roughness k / (ENV_LEVELS - 1).
enum { ENV_LEVELS = 6 };
// One draw's integers: mesh, five textures (-1 for the default), flags, first joint, the
// textures of the extensions' units (-1 for none), and its first instance and how many (0: not
// instanced, drawn once by its own matrix).
enum { DRAW_INTS = 19, DRAW_UNITS = 8, DRAW_FIRST_INSTANCE = 17, DRAW_INSTANCES = 18 };
// One instance's floats: its model matrix (16), applied after the draw's, and its tint (RGBA).
enum { INSTANCE_FLOATS = 20 };
enum { FLAG_BLEND = 1, FLAG_DOUBLE_SIDED = 2, FLAG_SKINNED = 8, FLAG_TRANSMIT = 16, FLAG_LINES = 32, FLAG_POINTS = 64,
       FLAG_MIRRORED = 128 };
// The mesh pipelines: opaque and blended, each culling back faces or none, each with
// counter-clockwise or (a mirrored draw's) clockwise its front ([0, 8)), for each of
// triangles, lines and points.
enum { SIDES = 8, PIPELINES = SIDES * 3 };
// The material's own textures, the extensions' units, the copy of the frame a transmissive draw
// refracts, and the environment: SDL_GPU's sixteen samplers a stage, all of them.
enum { SLOTS = 5, UNITS = 9, SAMPLERS = 16 };
// A material float: its flags (mesh.frag's `extra.w`), to which a transmissive draw adds 4; its
// thickness, which the draw's scale multiplies.
enum { MATERIAL_FLAGS = 55, MATERIAL_THICKNESS = 56 };
// A material's emissive colour (three floats) and its strength.
enum { MATERIAL_EMISSIVE = 48 };
// The glow's format, linear and past 1; how many levels the bloom halves it through, at most —
// it stops before one narrower than BLOOM_SMALLEST, so the glow spreads as far across any size
// of frame — and how strongly it is added back.
static const SDL_GPUTextureFormat GLOW_FORMAT = SDL_GPU_TEXTUREFORMAT_R16G16B16A16_FLOAT;
enum { BLOOM_LEVELS = 8, BLOOM_SMALLEST = 48 };
static const float BLOOM_STRENGTH = 0.8f;

struct Mesh {
    SDL_GPUBuffer *vertices, *indices;
    Uint32 index_count;
    int64_t vertex_count;
};

struct Texture {
    SDL_GPUTexture *texture;
    SDL_GPUSampler *sampler;
};

struct SamplerKey {
    int64_t mag, min, wrap_s, wrap_t;
    SDL_GPUSampler *sampler;
};

typedef struct LyraGpu3d {
    SDL_GPUDevice *device;
    SDL_Window *window;
    SDL_GPUTextureFormat format, depth_format;
    SDL_GPUSampleCount samples;
    SDL_GPUGraphicsPipeline *pipelines[PIPELINES];
    // How many pixels across a point is drawn: 1 on Vulkan, which draws others only where the
    // device's largePoints feature is on (SDL does not say); a few on Metal, as the screen's
    // pixels are many.
    float point_size;
    struct Mesh *meshes;
    int64_t mesh_count, mesh_cap;
    struct Texture *textures;
    int64_t texture_count, texture_cap;
    struct SamplerKey *samplers;
    int sampler_count, sampler_cap;
    // Slots a material leaves empty: white (base, metallic-roughness, occlusion, emission) and a
    // flat normal.
    SDL_GPUTexture *white, *flat;
    SDL_GPUSampler *plain;
    // The frame's joints and instances, each a storage buffer the vertex stage reads.
    SDL_GPUBuffer *joints, *instances;
    Uint32 joint_bytes, instance_bytes;
    // How many instances this frame was given: a draw reaching past them is not drawn, as the
    // shader would read past the buffer.
    int64_t instance_count;
    SDL_GPUTexture *color, *depth, *scene;
    // What the opaque draws made, mipmapped, for the transmissive ones to refract; its levels.
    SDL_GPUTexture *behind;
    Uint32 behind_levels;
    SDL_GPUSampler *clamped;
    // The environment map, prefiltered (NULL until one is given), its sampler (round in
    // longitude, clamped at the poles), its spherical harmonics, and the pass drawing it behind.
    SDL_GPUTexture *env;
    SDL_GPUSampler *env_sampler;
    Uint32 env_levels;
    float sh[SH_FLOATS];
    // The environment's exposure: its own (what brings its mean radiance to 1, the light the
    // viewer's own key, fill and sky give a white surface), and the stops added to it.
    float env_exposure, exposure_stops;
    SDL_GPUGraphicsPipeline *sky;
    // The glow (multisampled where the frame is, and resolved), the bloom's levels (half the
    // frame's size, a quarter, …), and the frame with its bloom added; the passes making them.
    SDL_GPUTexture *glow_color, *glow, *bloom[BLOOM_LEVELS], *final;
    int bloom_count;
    SDL_GPUGraphicsPipeline *bloom_down, *bloom_up, *composite;
    int width, height;
    bool keep;
    uint32_t *kept;
    int kept_w, kept_h;
} LyraGpu3d;

static SDL_GPUShaderFormat offered_formats(void) {
#ifdef __APPLE__
    const char *driver = getenv("SDL_GPU_DRIVER");
    if (driver && strcmp(driver, "vulkan") == 0) return SDL_GPU_SHADERFORMAT_SPIRV;
    return SDL_GPU_SHADERFORMAT_MSL;
#else
    return SDL_GPU_SHADERFORMAT_SPIRV;
#endif
}

static SDL_GPUShader *shader(LyraGpu3d *g, const struct LyraShader *s, SDL_GPUShaderStage stage) {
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

static SDL_GPUGraphicsPipeline *pipeline(LyraGpu3d *g, SDL_GPUShader *vs, SDL_GPUShader *fs, bool blend, bool cull,
                                         bool clockwise, SDL_GPUPrimitiveType type) {
    SDL_GPUVertexBufferDescription buffer = {
        .slot = 0, .pitch = VERTEX_FLOATS * sizeof(float), .input_rate = SDL_GPU_VERTEXINPUTRATE_VERTEX,
    };
    SDL_GPUVertexAttribute attrs[8] = {
        { .location = 0, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT3, .offset = 0 },
        { .location = 1, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT3, .offset = 3 * 4 },
        { .location = 2, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT2, .offset = 6 * 4 },
        { .location = 3, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT2, .offset = 8 * 4 },
        { .location = 4, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT4, .offset = 10 * 4 },
        { .location = 5, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT4, .offset = 14 * 4 },
        { .location = 6, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT4, .offset = 18 * 4 },
        { .location = 7, .format = SDL_GPU_VERTEXELEMENTFORMAT_FLOAT4, .offset = 22 * 4 },
    };
    SDL_GPUColorTargetDescription targets[2] = { {
        .format = g->format,
        .blend_state = {
            .enable_blend = blend,
            .src_color_blendfactor = SDL_GPU_BLENDFACTOR_SRC_ALPHA,
            .dst_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA,
            .color_blend_op = SDL_GPU_BLENDOP_ADD,
            .src_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE,
            .dst_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE_MINUS_SRC_ALPHA,
            .alpha_blend_op = SDL_GPU_BLENDOP_ADD,
        },
    } };
    // The glow, blended as the colour is.
    targets[1] = targets[0];
    targets[1].format = GLOW_FORMAT;
    SDL_GPUGraphicsPipelineCreateInfo info = {
        .vertex_shader = vs,
        .fragment_shader = fs,
        .vertex_input_state = {
            .vertex_buffer_descriptions = &buffer, .num_vertex_buffers = 1,
            .vertex_attributes = attrs, .num_vertex_attributes = 8,
        },
        .primitive_type = type,
        .rasterizer_state = {
            .fill_mode = SDL_GPU_FILLMODE_FILL,
            .cull_mode = cull && type == SDL_GPU_PRIMITIVETYPE_TRIANGLELIST ? SDL_GPU_CULLMODE_BACK : SDL_GPU_CULLMODE_NONE,
            .front_face = clockwise ? SDL_GPU_FRONTFACE_CLOCKWISE : SDL_GPU_FRONTFACE_COUNTER_CLOCKWISE,
        },
        .multisample_state = { .sample_count = g->samples },
        .depth_stencil_state = {
            .compare_op = SDL_GPU_COMPAREOP_LESS_OR_EQUAL,
            .enable_depth_test = true,
            .enable_depth_write = !blend,
        },
        .target_info = {
            .color_target_descriptions = targets, .num_color_targets = 2,
            .depth_stencil_format = g->depth_format, .has_depth_stencil_target = true,
        },
    };
    return SDL_CreateGPUGraphicsPipeline(g->device, &info);
}

// A pipeline drawing one triangle over the whole target (env.vert), into `format` at `samples`,
// depth neither tested nor written where the pass has a depth target. `glow`: a second target,
// the glow, as the model's passes have; `add`: added onto what the target holds.
static SDL_GPUGraphicsPipeline *fullscreen_pipeline(LyraGpu3d *g, SDL_GPUShader *fs, SDL_GPUTextureFormat format,
                                                    SDL_GPUSampleCount samples, bool depth, bool glow, bool add) {
    SDL_GPUShader *vs = shader(g, &env_vert, SDL_GPU_SHADERSTAGE_VERTEX);
    if (!vs) return NULL;
    SDL_GPUColorTargetDescription targets[2] = { { .format = format }, { .format = GLOW_FORMAT } };
    if (add) {
        targets[0].blend_state = (SDL_GPUColorTargetBlendState){
            .enable_blend = true,
            .src_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE, .dst_color_blendfactor = SDL_GPU_BLENDFACTOR_ONE,
            .color_blend_op = SDL_GPU_BLENDOP_ADD,
            .src_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ONE, .dst_alpha_blendfactor = SDL_GPU_BLENDFACTOR_ZERO,
            .alpha_blend_op = SDL_GPU_BLENDOP_ADD,
        };
    }
    SDL_GPUGraphicsPipelineCreateInfo info = {
        .vertex_shader = vs,
        .fragment_shader = fs,
        .primitive_type = SDL_GPU_PRIMITIVETYPE_TRIANGLELIST,
        .rasterizer_state = { .fill_mode = SDL_GPU_FILLMODE_FILL, .cull_mode = SDL_GPU_CULLMODE_NONE },
        .multisample_state = { .sample_count = samples },
        .depth_stencil_state = { .compare_op = SDL_GPU_COMPAREOP_ALWAYS },
        .target_info = {
            .color_target_descriptions = targets, .num_color_targets = glow ? 2 : 1,
            .depth_stencil_format = g->depth_format, .has_depth_stencil_target = depth,
        },
    };
    SDL_GPUGraphicsPipeline *p = SDL_CreateGPUGraphicsPipeline(g->device, &info);
    SDL_ReleaseGPUShader(g->device, vs);
    return p;
}

// `bytes` into `buffer` through a transfer buffer, in a command buffer of its own.
// `size` bytes copied into `buffer`. Cycling gives the buffer fresh memory when a frame still in
// flight reads it, so rewriting a mesh between frames never tears the one being drawn.
static bool upload_buffer(LyraGpu3d *g, SDL_GPUBuffer *buffer, const void *bytes, Uint32 size, bool cycle) {
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = size };
    SDL_GPUTransferBuffer *tb = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    if (!tb) return false;
    void *map = SDL_MapGPUTransferBuffer(g->device, tb, false);
    memcpy(map, bytes, size);
    SDL_UnmapGPUTransferBuffer(g->device, tb);
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTransferBufferLocation src = { .transfer_buffer = tb };
    SDL_GPUBufferRegion dst = { .buffer = buffer, .size = size };
    SDL_UploadToGPUBuffer(copy, &src, &dst, cycle);
    SDL_EndGPUCopyPass(copy);
    SDL_SubmitGPUCommandBuffer(cmd);
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
    return true;
}

// A texture of `w` × `h` RGBA bytes, with `levels` mip levels made from the first.
static SDL_GPUTexture *make_texture(LyraGpu3d *g, int w, int h, const uint8_t *rgba, Uint32 levels) {
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D,
        .format = SDL_GPU_TEXTUREFORMAT_R8G8B8A8_UNORM,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER | (levels > 1 ? SDL_GPU_TEXTUREUSAGE_COLOR_TARGET : 0),
        .width = (Uint32)w, .height = (Uint32)h, .layer_count_or_depth = 1, .num_levels = levels,
    };
    SDL_GPUTexture *t = SDL_CreateGPUTexture(g->device, &info);
    if (!t) return NULL;
    Uint32 size = (Uint32)(w * h * 4);
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = size };
    SDL_GPUTransferBuffer *tb = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    if (!tb) {
        SDL_ReleaseGPUTexture(g->device, t);
        return NULL;
    }
    void *map = SDL_MapGPUTransferBuffer(g->device, tb, false);
    memcpy(map, rgba, size);
    SDL_UnmapGPUTransferBuffer(g->device, tb);
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureTransferInfo src = { .transfer_buffer = tb, .pixels_per_row = (Uint32)w };
    SDL_GPUTextureRegion dst = { .texture = t, .w = (Uint32)w, .h = (Uint32)h, .d = 1 };
    SDL_UploadToGPUTexture(copy, &src, &dst, false);
    SDL_EndGPUCopyPass(copy);
    if (levels > 1) SDL_GenerateMipmapsForGPUTexture(cmd, t);
    SDL_SubmitGPUCommandBuffer(cmd);
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
    return t;
}

static SDL_GPUSamplerAddressMode wrap_of(int64_t code) {
    if (code == 33071) return SDL_GPU_SAMPLERADDRESSMODE_CLAMP_TO_EDGE;
    if (code == 33648) return SDL_GPU_SAMPLERADDRESSMODE_MIRRORED_REPEAT;
    return SDL_GPU_SAMPLERADDRESSMODE_REPEAT;
}

// The sampler for glTF's codes (0 for the renderer's choice: linear, mipmapped), made once.
static SDL_GPUSampler *sampler_for(LyraGpu3d *g, int64_t mag, int64_t min, int64_t wrap_s, int64_t wrap_t) {
    for (int i = 0; i < g->sampler_count; i++) {
        struct SamplerKey *k = &g->samplers[i];
        if (k->mag == mag && k->min == min && k->wrap_s == wrap_s && k->wrap_t == wrap_t) return k->sampler;
    }
    bool nearest_min = min == 9728 || min == 9984 || min == 9986;
    bool nearest_mip = min == 9984 || min == 9985;
    bool no_mips = min == 9728 || min == 9729;
    SDL_GPUSamplerCreateInfo info = {
        .mag_filter = mag == 9728 ? SDL_GPU_FILTER_NEAREST : SDL_GPU_FILTER_LINEAR,
        .min_filter = nearest_min ? SDL_GPU_FILTER_NEAREST : SDL_GPU_FILTER_LINEAR,
        .mipmap_mode = nearest_mip ? SDL_GPU_SAMPLERMIPMAPMODE_NEAREST : SDL_GPU_SAMPLERMIPMAPMODE_LINEAR,
        .address_mode_u = wrap_of(wrap_s),
        .address_mode_v = wrap_of(wrap_t),
        .address_mode_w = SDL_GPU_SAMPLERADDRESSMODE_REPEAT,
        .max_lod = no_mips ? 0.0f : 1000.0f,
        .max_anisotropy = 8.0f,
        .enable_anisotropy = !no_mips && mag != 9728,
    };
    SDL_GPUSampler *s = SDL_CreateGPUSampler(g->device, &info);
    if (g->sampler_count == g->sampler_cap) {
        g->sampler_cap = g->sampler_cap ? g->sampler_cap * 2 : 8;
        g->samplers = SDL_realloc(g->samplers, sizeof *g->samplers * (size_t)g->sampler_cap);
    }
    g->samplers[g->sampler_count++] = (struct SamplerKey){ mag, min, wrap_s, wrap_t, s };
    return s;
}

static SDL_GPUTextureFormat depth_format(SDL_GPUDevice *d) {
    SDL_GPUTextureFormat options[] = { SDL_GPU_TEXTUREFORMAT_D32_FLOAT, SDL_GPU_TEXTUREFORMAT_D24_UNORM };
    for (int i = 0; i < 2; i++)
        if (SDL_GPUTextureSupportsFormat(d, options[i], SDL_GPU_TEXTURETYPE_2D, SDL_GPU_TEXTUREUSAGE_DEPTH_STENCIL_TARGET))
            return options[i];
    return SDL_GPU_TEXTUREFORMAT_D16_UNORM;
}

LyraGpu3d *lyra_gpu3d_create(SDL_Window *window) {
    SDL_GPUDevice *device = SDL_CreateGPUDevice(offered_formats(), false, NULL);
    if (!device) return NULL;
    if (!SDL_ClaimWindowForGPUDevice(device, window)) {
        SDL_DestroyGPUDevice(device);
        return NULL;
    }
    LyraGpu3d *g = SDL_calloc(1, sizeof *g);
    g->device = device;
    g->window = window;
    g->format = SDL_GetGPUSwapchainTextureFormat(device, window);
    g->depth_format = depth_format(device);
    g->samples = SDL_GPUTextureSupportsSampleCount(device, g->format, SDL_GPU_SAMPLECOUNT_4) &&
                         SDL_GPUTextureSupportsSampleCount(device, GLOW_FORMAT, SDL_GPU_SAMPLECOUNT_4)
        ? SDL_GPU_SAMPLECOUNT_4 : SDL_GPU_SAMPLECOUNT_1;
    if (getenv("LYRA_GPU3D_NOMSAA")) g->samples = SDL_GPU_SAMPLECOUNT_1;
    SDL_GPUShader *vs = shader(g, &mesh_vert, SDL_GPU_SHADERSTAGE_VERTEX);
    SDL_GPUShader *fs = shader(g, &mesh_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    bool made = vs && fs;
    const SDL_GPUPrimitiveType types[3] = {
        SDL_GPU_PRIMITIVETYPE_TRIANGLELIST, SDL_GPU_PRIMITIVETYPE_LINELIST, SDL_GPU_PRIMITIVETYPE_POINTLIST,
    };
    for (int i = 0; made && i < PIPELINES; i++) {
        g->pipelines[i] = pipeline(g, vs, fs, (i & 1) != 0, (i & 2) != 0, (i & 4) != 0, types[i / SIDES]);
        made = g->pipelines[i] != NULL;
    }
    g->point_size = SDL_strcmp(SDL_GetGPUDeviceDriver(device), "metal") == 0 ? 3.0f : 1.0f;
    if (vs) SDL_ReleaseGPUShader(device, vs);
    if (fs) SDL_ReleaseGPUShader(device, fs);
    if (!made) {
        SDL_Log("gpu3d: %s", SDL_GetError());
        for (int i = 0; i < PIPELINES; i++)
            if (g->pipelines[i]) SDL_ReleaseGPUGraphicsPipeline(device, g->pipelines[i]);
        SDL_ReleaseWindowFromGPUDevice(device, window);
        SDL_DestroyGPUDevice(device);
        SDL_free(g);
        return NULL;
    }
    uint8_t white[4] = { 255, 255, 255, 255 };
    uint8_t flat[4] = { 128, 128, 255, 255 };
    g->white = make_texture(g, 1, 1, white, 1);
    g->flat = make_texture(g, 1, 1, flat, 1);
    g->plain = sampler_for(g, 0, 0, 10497, 10497);
    // Linear between mip levels, clamped at the frame's edges.
    g->clamped = sampler_for(g, 9729, 9987, 33071, 33071);
    g->env_sampler = sampler_for(g, 9729, 9987, 10497, 33071);
    SDL_GPUShader *sky = shader(g, &sky_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    if (sky) {
        g->sky = fullscreen_pipeline(g, sky, g->format, g->samples, true, true, false);
        SDL_ReleaseGPUShader(device, sky);
    }
    SDL_GPUShader *down = shader(g, &bloom_down_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    SDL_GPUShader *up = shader(g, &bloom_up_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    SDL_GPUShader *composite = shader(g, &composite_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    if (down) g->bloom_down = fullscreen_pipeline(g, down, GLOW_FORMAT, SDL_GPU_SAMPLECOUNT_1, false, false, false);
    if (up) g->bloom_up = fullscreen_pipeline(g, up, GLOW_FORMAT, SDL_GPU_SAMPLECOUNT_1, false, false, true);
    if (composite)
        g->composite = fullscreen_pipeline(g, composite, g->format, SDL_GPU_SAMPLECOUNT_1, false, false, false);
    if (down) SDL_ReleaseGPUShader(device, down);
    if (up) SDL_ReleaseGPUShader(device, up);
    if (composite) SDL_ReleaseGPUShader(device, composite);
    return g;
}

static void release_targets(LyraGpu3d *g) {
    if (g->color) SDL_ReleaseGPUTexture(g->device, g->color);
    if (g->depth) SDL_ReleaseGPUTexture(g->device, g->depth);
    if (g->scene) SDL_ReleaseGPUTexture(g->device, g->scene);
    if (g->behind) SDL_ReleaseGPUTexture(g->device, g->behind);
    if (g->glow_color) SDL_ReleaseGPUTexture(g->device, g->glow_color);
    if (g->glow) SDL_ReleaseGPUTexture(g->device, g->glow);
    if (g->final) SDL_ReleaseGPUTexture(g->device, g->final);
    for (int i = 0; i < g->bloom_count; i++) SDL_ReleaseGPUTexture(g->device, g->bloom[i]);
    g->color = g->depth = g->scene = g->behind = g->glow_color = g->glow = g->final = NULL;
    g->bloom_count = 0;
}

void lyra_gpu3d_destroy(LyraGpu3d *g) {
    if (!g) return;
    SDL_WaitForGPUIdle(g->device);
    release_targets(g);
    for (int64_t i = 0; i < g->mesh_count; i++) {
        if (g->meshes[i].vertices) SDL_ReleaseGPUBuffer(g->device, g->meshes[i].vertices);
        if (g->meshes[i].indices) SDL_ReleaseGPUBuffer(g->device, g->meshes[i].indices);
    }
    for (int64_t i = 0; i < g->texture_count; i++)
        if (g->textures[i].texture) SDL_ReleaseGPUTexture(g->device, g->textures[i].texture);
    for (int i = 0; i < g->sampler_count; i++) SDL_ReleaseGPUSampler(g->device, g->samplers[i].sampler);
    if (g->white) SDL_ReleaseGPUTexture(g->device, g->white);
    if (g->flat) SDL_ReleaseGPUTexture(g->device, g->flat);
    if (g->env) SDL_ReleaseGPUTexture(g->device, g->env);
    if (g->sky) SDL_ReleaseGPUGraphicsPipeline(g->device, g->sky);
    if (g->bloom_down) SDL_ReleaseGPUGraphicsPipeline(g->device, g->bloom_down);
    if (g->bloom_up) SDL_ReleaseGPUGraphicsPipeline(g->device, g->bloom_up);
    if (g->composite) SDL_ReleaseGPUGraphicsPipeline(g->device, g->composite);
    if (g->joints) SDL_ReleaseGPUBuffer(g->device, g->joints);
    if (g->instances) SDL_ReleaseGPUBuffer(g->device, g->instances);
    for (int i = 0; i < PIPELINES; i++) SDL_ReleaseGPUGraphicsPipeline(g->device, g->pipelines[i]);
    SDL_ReleaseWindowFromGPUDevice(g->device, g->window);
    SDL_DestroyGPUDevice(g->device);
    SDL_free(g->meshes);
    SDL_free(g->textures);
    SDL_free(g->samplers);
    SDL_free(g->kept);
    SDL_free(g);
}

// A mesh of `vertex_count` vertices (VERTEX_FLOATS each) and `index_count` indices kept on the
// GPU; its number, or -1.
int64_t lyra_gpu3d_mesh(LyraGpu3d *g, const float *vertices, int64_t vertex_count, const uint32_t *indices,
                        int64_t index_count) {
    if (vertex_count <= 0 || index_count <= 0) return -1;
    Uint32 vbytes = (Uint32)(vertex_count * VERTEX_FLOATS * sizeof(float));
    Uint32 ibytes = (Uint32)(index_count * sizeof(uint32_t));
    SDL_GPUBufferCreateInfo vinfo = { .usage = SDL_GPU_BUFFERUSAGE_VERTEX, .size = vbytes };
    SDL_GPUBufferCreateInfo iinfo = { .usage = SDL_GPU_BUFFERUSAGE_INDEX, .size = ibytes };
    struct Mesh m = {
        .vertices = SDL_CreateGPUBuffer(g->device, &vinfo),
        .indices = SDL_CreateGPUBuffer(g->device, &iinfo),
        .index_count = (Uint32)index_count,
        .vertex_count = vertex_count,
    };
    if (!m.vertices || !m.indices || !upload_buffer(g, m.vertices, vertices, vbytes, false) ||
        !upload_buffer(g, m.indices, indices, ibytes, false)) {
        if (m.vertices) SDL_ReleaseGPUBuffer(g->device, m.vertices);
        if (m.indices) SDL_ReleaseGPUBuffer(g->device, m.indices);
        return -1;
    }
    for (int64_t i = 0; i < g->mesh_count; i++) {
        if (!g->meshes[i].vertices) {
            g->meshes[i] = m;
            return i;
        }
    }
    if (g->mesh_count == g->mesh_cap) {
        g->mesh_cap = g->mesh_cap ? g->mesh_cap * 2 : 16;
        g->meshes = SDL_realloc(g->meshes, sizeof *g->meshes * (size_t)g->mesh_cap);
    }
    g->meshes[g->mesh_count] = m;
    return g->mesh_count++;
}

// Mesh `id`'s vertices replaced by as many new ones (a morphed mesh, each frame); false where it
// is none or the count differs.
bool lyra_gpu3d_update_mesh(LyraGpu3d *g, int64_t id, const float *vertices, int64_t vertex_count) {
    if (id < 0 || id >= g->mesh_count || !g->meshes[id].vertices) return false;
    if (vertex_count != g->meshes[id].vertex_count) return false;
    Uint32 vbytes = (Uint32)(vertex_count * VERTEX_FLOATS * sizeof(float));
    return upload_buffer(g, g->meshes[id].vertices, vertices, vbytes, true);
}

bool lyra_gpu3d_release_mesh(LyraGpu3d *g, int64_t id) {
    if (id < 0 || id >= g->mesh_count || !g->meshes[id].vertices) return false;
    SDL_ReleaseGPUBuffer(g->device, g->meshes[id].vertices);
    SDL_ReleaseGPUBuffer(g->device, g->meshes[id].indices);
    g->meshes[id] = (struct Mesh){ 0 };
    return true;
}

// `w` × `h` RGBA bytes kept as a texture sampled as glTF's codes say, mipmapped unless its
// minification filter says otherwise; its number, or -1.
int64_t lyra_gpu3d_texture(LyraGpu3d *g, int64_t w, int64_t h, const uint8_t *rgba, int64_t mag, int64_t min,
                           int64_t wrap_s, int64_t wrap_t) {
    if (w <= 0 || h <= 0) return -1;
    Uint32 levels = 1;
    if (min != 9728 && min != 9729) {
        int64_t side = w > h ? w : h;
        while ((side >> levels) > 0) levels++;
    }
    struct Texture t = {
        .texture = make_texture(g, (int)w, (int)h, rgba, levels),
        .sampler = sampler_for(g, mag, min, wrap_s, wrap_t),
    };
    if (!t.texture) return -1;
    for (int64_t i = 0; i < g->texture_count; i++) {
        if (!g->textures[i].texture) {
            g->textures[i] = t;
            return i;
        }
    }
    if (g->texture_count == g->texture_cap) {
        g->texture_cap = g->texture_cap ? g->texture_cap * 2 : 16;
        g->textures = SDL_realloc(g->textures, sizeof *g->textures * (size_t)g->texture_cap);
    }
    g->textures[g->texture_count] = t;
    return g->texture_count++;
}

bool lyra_gpu3d_release_texture(LyraGpu3d *g, int64_t id) {
    if (id < 0 || id >= g->texture_count || !g->textures[id].texture) return false;
    SDL_ReleaseGPUTexture(g->device, g->textures[id].texture);
    g->textures[id] = (struct Texture){ 0 };
    return true;
}

// `f` as a half float (IEEE 754 binary16), rounded to nearest, too large a value the largest.
static uint16_t half_of(float f) {
    uint32_t x;
    memcpy(&x, &f, 4);
    uint32_t sign = (x >> 16) & 0x8000;
    int32_t e = (int32_t)((x >> 23) & 0xff) - 127 + 15;
    uint32_t mant = x & 0x7fffff;
    if (e >= 31) return (uint16_t)(sign | 0x7bff);
    if (e <= 0) {
        if (e < -10) return (uint16_t)sign;
        mant |= 0x800000;
        uint32_t shift = (uint32_t)(14 - e);
        return (uint16_t)(sign | ((mant + (1u << (shift - 1))) >> shift));
    }
    uint32_t h = sign | ((uint32_t)e << 10) | (mant >> 13);
    if (mant & 0x1000) h++;
    return (uint16_t)h;
}

// The equirectangular mapping's direction at pixel (x, y) of a `w` × `h` image — environment.glsl's
// `direction_of` at the pixel's middle — and the solid angle the pixel covers.
static float pixel_direction(int x, int y, int w, int h, float d[3]) {
    float phi = (((float)x + 0.5f) / (float)w - 0.5f) * 2.0f * PI_F;
    float theta = ((float)y + 0.5f) / (float)h * PI_F;
    d[0] = sinf(theta) * sinf(phi);
    d[1] = cosf(theta);
    d[2] = -sinf(theta) * cosf(phi);
    return (2.0f * PI_F / (float)w) * (PI_F / (float)h) * sinf(theta);
}

// The environment's nine spherical harmonics, convolved with the cosine and divided by pi (the
// lobes' factors 1, 2/3 and 1/4), into `sh` as mesh.frag's `Lights.sh` reads them.
static void spherical_harmonics(const float *rgb, int w, int h, float sh[SH_FLOATS]) {
    double sum[9][3] = { { 0 } };
    for (int y = 0; y < h; y++)
        for (int x = 0; x < w; x++) {
            float d[3];
            double area = pixel_direction(x, y, w, h, d);
            double b[9] = {
                0.282095, 0.488603 * d[1], 0.488603 * d[2], 0.488603 * d[0],
                1.092548 * d[0] * d[1], 1.092548 * d[1] * d[2], 0.315392 * (3.0 * d[2] * d[2] - 1.0),
                1.092548 * d[0] * d[2], 0.546274 * (d[0] * d[0] - d[1] * d[1]),
            };
            const float *c = rgb + ((size_t)y * (size_t)w + (size_t)x) * 3;
            for (int k = 0; k < 9; k++)
                for (int ch = 0; ch < 3; ch++) sum[k][ch] += c[ch] * b[k] * area;
        }
    const double lobe[9] = { 1.0, 2.0 / 3.0, 2.0 / 3.0, 2.0 / 3.0, 0.25, 0.25, 0.25, 0.25, 0.25 };
    for (int k = 0; k < 9; k++) {
        for (int ch = 0; ch < 3; ch++) sh[k * 4 + ch] = (float)(sum[k][ch] * lobe[k]);
        sh[k * 4 + 3] = 0.0f;
    }
}

// `env` (its harmonics in `g->sh` already) as the environment from now on, in place of any
// before it: exposed by its own mean light where `automatic` (a panorama of any brightness),
// as it is otherwise (a file's own, whose light is as its author set it).
static void take_environment(LyraGpu3d *g, SDL_GPUTexture *env, Uint32 levels, bool automatic) {
    if (g->env) SDL_ReleaseGPUTexture(g->device, g->env);
    g->env = env;
    g->env_levels = levels;
    // The first harmonic times its basis is the mean radiance over the sphere.
    float mean = 0.282095f * (0.2126f * g->sh[0] + 0.7152f * g->sh[1] + 0.0722f * g->sh[2]);
    g->env_exposure = automatic && mean > 0.0f ? fminf(fmaxf(1.0f / mean, 1.0f / 256.0f), 256.0f) : 1.0f;
}

// An environment map lighting the frames from now on: `rgb` (`w` × `h`, three linear floats a
// pixel, equirectangular as environment.glsl maps it) uploaded as half floats, mipmapped, and
// prefiltered by prefilter.frag into ENV_LEVELS levels, roughness 0 to 1; its spherical
// harmonics worked out for the diffuse light. False where it could not be made.
bool lyra_gpu3d_environment(LyraGpu3d *g, const float *rgb, int64_t w, int64_t h) {
    if (w < 2 || h < 2 || w > 16384 || h > 16384) return false;
    Uint32 source_levels = 1;
    for (int64_t side = w > h ? w : h; side > 1; side /= 2) source_levels++;
    SDL_GPUTextureFormat format = SDL_GPU_TEXTUREFORMAT_R16G16B16A16_FLOAT;
    SDL_GPUTextureCreateInfo sinfo = {
        .type = SDL_GPU_TEXTURETYPE_2D, .format = format,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER | SDL_GPU_TEXTUREUSAGE_COLOR_TARGET,
        .width = (Uint32)w, .height = (Uint32)h, .layer_count_or_depth = 1, .num_levels = source_levels,
    };
    SDL_GPUTexture *source = SDL_CreateGPUTexture(g->device, &sinfo);
    SDL_GPUTextureCreateInfo einfo = sinfo;
    einfo.num_levels = ENV_LEVELS < source_levels ? ENV_LEVELS : source_levels;
    SDL_GPUTexture *env = SDL_CreateGPUTexture(g->device, &einfo);
    SDL_GPUShader *fs = shader(g, &prefilter_frag, SDL_GPU_SHADERSTAGE_FRAGMENT);
    SDL_GPUGraphicsPipeline *prefilter = fs ? fullscreen_pipeline(g, fs, format, SDL_GPU_SAMPLECOUNT_1, false, false, false) : NULL;
    if (fs) SDL_ReleaseGPUShader(g->device, fs);
    Uint32 size = (Uint32)(w * h * 8);
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = size };
    SDL_GPUTransferBuffer *tb = source && env && prefilter ? SDL_CreateGPUTransferBuffer(g->device, &tinfo) : NULL;
    if (!tb) {
        SDL_Log("gpu3d: no environment: %s", SDL_GetError());
        if (source) SDL_ReleaseGPUTexture(g->device, source);
        if (env) SDL_ReleaseGPUTexture(g->device, env);
        if (prefilter) SDL_ReleaseGPUGraphicsPipeline(g->device, prefilter);
        return false;
    }
    uint16_t *halves = SDL_MapGPUTransferBuffer(g->device, tb, false);
    for (int64_t i = 0; i < w * h; i++) {
        for (int c = 0; c < 3; c++) halves[i * 4 + c] = half_of(rgb[i * 3 + c]);
        halves[i * 4 + 3] = 0x3c00;
    }
    SDL_UnmapGPUTransferBuffer(g->device, tb);
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureTransferInfo src = { .transfer_buffer = tb, .pixels_per_row = (Uint32)w };
    SDL_GPUTextureRegion dst = { .texture = source, .w = (Uint32)w, .h = (Uint32)h, .d = 1 };
    SDL_UploadToGPUTexture(copy, &src, &dst, false);
    SDL_EndGPUCopyPass(copy);
    SDL_GenerateMipmapsForGPUTexture(cmd, source);
    for (Uint32 level = 0; level < einfo.num_levels; level++) {
        SDL_GPUColorTargetInfo color = {
            .texture = env, .mip_level = level,
            .load_op = SDL_GPU_LOADOP_DONT_CARE, .store_op = SDL_GPU_STOREOP_STORE,
        };
        SDL_GPURenderPass *pass = SDL_BeginGPURenderPass(cmd, &color, 1, NULL);
        Uint32 lw = (Uint32)w >> level, lh = (Uint32)h >> level;
        SDL_GPUViewport view = { 0, 0, (float)(lw ? lw : 1), (float)(lh ? lh : 1), 0.0f, 1.0f };
        SDL_SetGPUViewport(pass, &view);
        SDL_BindGPUGraphicsPipeline(pass, prefilter);
        float info[4] = { (float)level / (float)(einfo.num_levels - 1), (float)w, (float)h, 0.0f };
        SDL_PushGPUFragmentUniformData(cmd, 0, info, sizeof info);
        SDL_GPUTextureSamplerBinding b = { source, g->env_sampler };
        SDL_BindGPUFragmentSamplers(pass, 0, &b, 1);
        SDL_DrawGPUPrimitives(pass, 3, 1, 0, 0);
        SDL_EndGPURenderPass(pass);
    }
    SDL_GPUFence *fence = SDL_SubmitGPUCommandBufferAndAcquireFence(cmd);
    if (fence) {
        SDL_WaitForGPUFences(g->device, true, &fence, 1);
        SDL_ReleaseGPUFence(g->device, fence);
    }
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
    SDL_ReleaseGPUTexture(g->device, source);
    SDL_ReleaseGPUGraphicsPipeline(g->device, prefilter);
    spherical_harmonics(rgb, (int)w, (int)h, g->sh);
    take_environment(g, env, einfo.num_levels, true);
    return true;
}

// The direction a file's cube map (EXT_lights_image_based) is read in for the glTF direction
// `d`, as Babylon.js reads it: in its left-handed world, whose x is glTF's -x, turned by the
// light's rotation `q` (x, y, z, w).
static void cube_direction(const float d[3], const float q[4], float c[3]) {
    float v[3] = { -d[0], d[1], d[2] };
    // v + 2w(u × v) + 2u × (u × v), u the quaternion's vector part.
    float t[3] = {
        2.0f * (q[1] * v[2] - q[2] * v[1]),
        2.0f * (q[2] * v[0] - q[0] * v[2]),
        2.0f * (q[0] * v[1] - q[1] * v[0]),
    };
    c[0] = v[0] + q[3] * t[0] + (q[1] * t[2] - q[2] * t[1]);
    c[1] = v[1] + q[3] * t[1] + (q[2] * t[0] - q[0] * t[2]);
    c[2] = v[2] + q[3] * t[2] + (q[0] * t[1] - q[1] * t[0]);
}

// The light a cube map's level holds toward `c`: `faces` six `s` × `s` faces of three floats a
// pixel (+X, -X, +Y, -Y, +Z, -Z, each's rows top to bottom), read as OpenGL reads a cube map but
// each face flipped top to bottom, between the four nearest pixels of the face it falls on.
static void cube_sample(const float *faces, int s, const float c[3], float out[3]) {
    float ax = fabsf(c[0]), ay = fabsf(c[1]), az = fabsf(c[2]);
    int face;
    float ma, sc, tc;
    if (ax >= ay && ax >= az) {
        face = c[0] > 0.0f ? 0 : 1, ma = ax, sc = c[0] > 0.0f ? -c[2] : c[2], tc = -c[1];
    } else if (ay >= az) {
        face = c[1] > 0.0f ? 2 : 3, ma = ay, sc = c[0], tc = c[1] > 0.0f ? c[2] : -c[2];
    } else {
        face = c[2] > 0.0f ? 4 : 5, ma = az, sc = c[2] > 0.0f ? c[0] : -c[0], tc = -c[1];
    }
    float x = (sc / ma + 1.0f) * 0.5f * (float)s - 0.5f;
    // The extension stores each face upside down, as glTF's texture space has it.
    float y = (1.0f - tc / ma) * 0.5f * (float)s - 0.5f;
    x = fminf(fmaxf(x, 0.0f), (float)(s - 1));
    y = fminf(fmaxf(y, 0.0f), (float)(s - 1));
    int x0 = (int)x, y0 = (int)y;
    int x1 = x0 + 1 < s ? x0 + 1 : x0, y1 = y0 + 1 < s ? y0 + 1 : y0;
    float fx = x - (float)x0, fy = y - (float)y0;
    const float *f = faces + (size_t)face * (size_t)s * (size_t)s * 3;
    for (int ch = 0; ch < 3; ch++) {
        float a = f[((size_t)y0 * s + x0) * 3 + ch], b = f[((size_t)y0 * s + x1) * 3 + ch];
        float cc = f[((size_t)y1 * s + x0) * 3 + ch], dd = f[((size_t)y1 * s + x1) * 3 + ch];
        out[ch] = (a + (b - a) * fx) + ((cc + (dd - cc) * fx) - (a + (b - a) * fx)) * fy;
    }
}

// A file's harmonics (EXT_lights_image_based: nine RGB triples of the light arriving, in the
// usual basis, in the frame its cube map is read in — `cube_direction`'s) as mesh.frag's
// `Lights.sh`: projected onto the same basis in glTF's world by summing them over the sphere,
// which also turns them as the cube map is turned, then convolved with the cosine and divided
// by pi as `spherical_harmonics` leaves its own, and scaled. So read, EnvironmentTest's agree in
// sign, band by band, with its own faces' (COMPLETED.md 12/07).
static void file_harmonics(const float *coefficients, const float q[4], float intensity, float sh[SH_FLOATS]) {
    double sum[9][3] = { { 0 } };
    const int w = 128, h = 64;
    for (int y = 0; y < h; y++)
        for (int x = 0; x < w; x++) {
            float d[3], c[3];
            double area = pixel_direction(x, y, w, h, d);
            cube_direction(d, q, c);
            double from[9] = {
                0.282095, 0.488603 * c[1], 0.488603 * c[2], 0.488603 * c[0],
                1.092548 * c[0] * c[1], 1.092548 * c[1] * c[2], 0.315392 * (3.0 * c[2] * c[2] - 1.0),
                1.092548 * c[0] * c[2], 0.546274 * (c[0] * c[0] - c[1] * c[1]),
            };
            double to[9] = {
                0.282095, 0.488603 * d[1], 0.488603 * d[2], 0.488603 * d[0],
                1.092548 * d[0] * d[1], 1.092548 * d[1] * d[2], 0.315392 * (3.0 * d[2] * d[2] - 1.0),
                1.092548 * d[0] * d[2], 0.546274 * (d[0] * d[0] - d[1] * d[1]),
            };
            for (int ch = 0; ch < 3; ch++) {
                double f = 0.0;
                for (int k = 0; k < 9; k++) f += coefficients[k * 3 + ch] * from[k];
                for (int k = 0; k < 9; k++) sum[k][ch] += f * to[k] * area;
            }
        }
    const double lobe[9] = { 1.0, 2.0 / 3.0, 2.0 / 3.0, 2.0 / 3.0, 0.25, 0.25, 0.25, 0.25, 0.25 };
    for (int k = 0; k < 9; k++) {
        for (int ch = 0; ch < 3; ch++) sh[k * 4 + ch] = (float)(sum[k][ch] * lobe[k] * intensity);
        sh[k * 4 + 3] = 0.0f;
    }
}

// The environment a file carries (EXT_lights_image_based) lighting the frames from now on:
// `faces` its cube map's `levels` levels, each six faces (as `cube_sample` reads them) of
// `size` >> level pixels a side, already filtered for roughness 0 to 1, laid out in turn — each
// level turned into the equirectangular map's matching level, as `rotation` (x, y, z, w) turns
// it and `intensity` scales it; `coefficients` its 27 harmonics. False where it could not be
// made.
bool lyra_gpu3d_environment_cube(LyraGpu3d *g, const float *faces, int64_t size, int64_t levels,
                                 const float *coefficients, const float *rotation, float intensity) {
    if (size < 1 || size > 4096 || levels < 1 || (size >> (levels - 1)) < 1) return false;
    Uint32 w = (Uint32)size * 4, h = (Uint32)size * 2;
    SDL_GPUTextureFormat format = SDL_GPU_TEXTUREFORMAT_R16G16B16A16_FLOAT;
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D, .format = format, .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER,
        .width = w, .height = h, .layer_count_or_depth = 1, .num_levels = (Uint32)levels,
    };
    SDL_GPUTexture *env = SDL_CreateGPUTexture(g->device, &info);
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = w * h * 8 };
    SDL_GPUTransferBuffer *tb = env ? SDL_CreateGPUTransferBuffer(g->device, &tinfo) : NULL;
    if (!tb) {
        SDL_Log("gpu3d: no environment: %s", SDL_GetError());
        if (env) SDL_ReleaseGPUTexture(g->device, env);
        return false;
    }
    const float *level_faces = faces;
    for (Uint32 level = 0; level < (Uint32)levels; level++) {
        int s = (int)(size >> level);
        Uint32 lw = w >> level, lh = h >> level;
        uint16_t *halves = SDL_MapGPUTransferBuffer(g->device, tb, true);
        for (Uint32 y = 0; y < lh; y++)
            for (Uint32 x = 0; x < lw; x++) {
                float d[3], c[3], rgb[3];
                pixel_direction((int)x, (int)y, (int)lw, (int)lh, d);
                cube_direction(d, rotation, c);
                cube_sample(level_faces, s, c, rgb);
                uint16_t *p = halves + ((size_t)y * lw + x) * 4;
                for (int ch = 0; ch < 3; ch++) p[ch] = half_of(rgb[ch] * intensity);
                p[3] = 0x3c00;
            }
        SDL_UnmapGPUTransferBuffer(g->device, tb);
        SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
        SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
        SDL_GPUTextureTransferInfo src = { .transfer_buffer = tb, .pixels_per_row = lw };
        SDL_GPUTextureRegion dst = { .texture = env, .mip_level = level, .w = lw, .h = lh, .d = 1 };
        SDL_UploadToGPUTexture(copy, &src, &dst, false);
        SDL_EndGPUCopyPass(copy);
        SDL_SubmitGPUCommandBuffer(cmd);
        level_faces += (size_t)6 * (size_t)s * (size_t)s * 3;
    }
    SDL_WaitForGPUIdle(g->device);
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
    file_harmonics(coefficients, rotation, intensity, g->sh);
    take_environment(g, env, (Uint32)levels, false);
    return true;
}

// The stops the environment's exposure is moved by, up (positive) or down, from its own.
void lyra_gpu3d_exposure(LyraGpu3d *g, float stops) { g->exposure_stops = stops; }

// The environment's own exposure, in stops: what brings its mean radiance to 1. 0 without one.
float lyra_gpu3d_environment_stops(LyraGpu3d *g) { return g->env ? log2f(g->env_exposure) : 0.0f; }

static SDL_GPUTexture *sized_target(LyraGpu3d *g, SDL_GPUTextureFormat format, SDL_GPUTextureUsageFlags usage,
                                    SDL_GPUSampleCount samples, int w, int h) {
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D, .format = format, .usage = usage,
        .width = (Uint32)w, .height = (Uint32)h, .layer_count_or_depth = 1, .num_levels = 1,
        .sample_count = samples,
    };
    return SDL_CreateGPUTexture(g->device, &info);
}

static SDL_GPUTexture *target(LyraGpu3d *g, SDL_GPUTextureFormat format, SDL_GPUTextureUsageFlags usage,
                              SDL_GPUSampleCount samples) {
    return sized_target(g, format, usage, samples, g->width, g->height);
}

static void ensure_targets(LyraGpu3d *g, int w, int h) {
    if (g->scene && g->width == w && g->height == h) return;
    release_targets(g);
    g->width = w;
    g->height = h;
    g->scene = target(g, g->format, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET | SDL_GPU_TEXTUREUSAGE_SAMPLER,
                      SDL_GPU_SAMPLECOUNT_1);
    if (g->samples != SDL_GPU_SAMPLECOUNT_1)
        g->color = target(g, g->format, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, g->samples);
    g->depth = target(g, g->depth_format, SDL_GPU_TEXTUREUSAGE_DEPTH_STENCIL_TARGET, g->samples);
    SDL_GPUTextureUsageFlags drawn = SDL_GPU_TEXTUREUSAGE_COLOR_TARGET | SDL_GPU_TEXTUREUSAGE_SAMPLER;
    g->glow = target(g, GLOW_FORMAT, drawn, SDL_GPU_SAMPLECOUNT_1);
    if (g->samples != SDL_GPU_SAMPLECOUNT_1)
        g->glow_color = target(g, GLOW_FORMAT, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, g->samples);
    g->final = target(g, g->format, SDL_GPU_TEXTUREUSAGE_COLOR_TARGET, SDL_GPU_SAMPLECOUNT_1);
    while (g->bloom_count < BLOOM_LEVELS && (w >> (g->bloom_count + 1)) >= BLOOM_SMALLEST &&
           (h >> (g->bloom_count + 1)) >= 4) {
        int k = g->bloom_count + 1;
        g->bloom[g->bloom_count++] = sized_target(g, GLOW_FORMAT, drawn, SDL_GPU_SAMPLECOUNT_1, w >> k, h >> k);
    }
    Uint32 levels = 1;
    for (int side = w > h ? w : h; side > 1; side /= 2) levels++;
    SDL_GPUTextureCreateInfo info = {
        .type = SDL_GPU_TEXTURETYPE_2D, .format = g->format,
        .usage = SDL_GPU_TEXTUREUSAGE_SAMPLER | SDL_GPU_TEXTUREUSAGE_COLOR_TARGET,
        .width = (Uint32)w, .height = (Uint32)h, .layer_count_or_depth = 1, .num_levels = levels,
    };
    g->behind = SDL_CreateGPUTexture(g->device, &info);
    g->behind_levels = g->behind ? levels : 0;
}

// `*buffer` (`*have` bytes) grown to hold `bytes` storage, doubling from 4 KB; false where it
// could not be made.
static bool ensure_storage(LyraGpu3d *g, SDL_GPUBuffer **buffer, Uint32 *have, Uint32 bytes) {
    if (bytes < 64) bytes = 64;
    if (*buffer && *have >= bytes) return true;
    if (*buffer) SDL_ReleaseGPUBuffer(g->device, *buffer);
    Uint32 size = *have ? *have : 4096;
    while (size < bytes) size *= 2;
    SDL_GPUBufferCreateInfo info = { .usage = SDL_GPU_BUFFERUSAGE_GRAPHICS_STORAGE_READ, .size = size };
    *buffer = SDL_CreateGPUBuffer(g->device, &info);
    *have = *buffer ? size : 0;
    return *buffer != NULL;
}

// `bytes` of `data` copied into `buffer` through a transfer buffer, in a copy pass of `cmd`.
static void upload(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, SDL_GPUBuffer *buffer, const void *data, Uint32 bytes) {
    if (bytes == 0) return;
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_UPLOAD, .size = bytes };
    SDL_GPUTransferBuffer *tb = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    void *map = SDL_MapGPUTransferBuffer(g->device, tb, false);
    memcpy(map, data, bytes);
    SDL_UnmapGPUTransferBuffer(g->device, tb);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTransferBufferLocation src = { .transfer_buffer = tb };
    SDL_GPUBufferRegion dst = { .buffer = buffer, .size = bytes };
    SDL_UploadToGPUBuffer(copy, &src, &dst, false);
    SDL_EndGPUCopyPass(copy);
    SDL_ReleaseGPUTransferBuffer(g->device, tb);
}

// One of the bloom's passes: `source` (`sw` × `sh`) read through `pipeline` into `target` (`tw` ×
// `th`), added to what it holds where `add`.
static void bloom_pass(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, SDL_GPUGraphicsPipeline *pipeline,
                       SDL_GPUTexture *source, int sw, int sh, SDL_GPUTexture *target, int tw, int th, bool add) {
    SDL_GPUColorTargetInfo color = {
        .texture = target,
        .load_op = add ? SDL_GPU_LOADOP_LOAD : SDL_GPU_LOADOP_DONT_CARE,
        .store_op = SDL_GPU_STOREOP_STORE,
    };
    SDL_GPURenderPass *pass = SDL_BeginGPURenderPass(cmd, &color, 1, NULL);
    SDL_BindGPUGraphicsPipeline(pass, pipeline);
    float texel[4] = { 1.0f / (float)sw, 1.0f / (float)sh, 1.0f / (float)tw, 1.0f / (float)th };
    SDL_PushGPUFragmentUniformData(cmd, 0, texel, sizeof texel);
    SDL_GPUTextureSamplerBinding b = { source, g->clamped };
    SDL_BindGPUFragmentSamplers(pass, 0, &b, 1);
    SDL_DrawGPUPrimitives(pass, 3, 1, 0, 0);
    SDL_EndGPURenderPass(pass);
}

// The glow blurred and added to `scene` in `final`: halved down the bloom's levels, each a
// filtered copy of the one above, then added back up, each level onto the one above it
// through a tent, so the first holds every level's spread; that, at its strength, over the frame.
static void bloom(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, int w, int h) {
    for (int i = 0; i < g->bloom_count; i++) {
        SDL_GPUTexture *source = i == 0 ? g->glow : g->bloom[i - 1];
        int sw = i == 0 ? w : w >> i, sh = i == 0 ? h : h >> i;
        bloom_pass(g, cmd, g->bloom_down, source, sw, sh, g->bloom[i], w >> (i + 1), h >> (i + 1), false);
    }
    for (int i = g->bloom_count - 2; i >= 0; i--)
        bloom_pass(g, cmd, g->bloom_up, g->bloom[i + 1], w >> (i + 2), h >> (i + 2), g->bloom[i], w >> (i + 1),
                   h >> (i + 1), true);
    SDL_GPUColorTargetInfo color = {
        .texture = g->final, .load_op = SDL_GPU_LOADOP_DONT_CARE, .store_op = SDL_GPU_STOREOP_STORE,
    };
    SDL_GPURenderPass *pass = SDL_BeginGPURenderPass(cmd, &color, 1, NULL);
    SDL_BindGPUGraphicsPipeline(pass, g->composite);
    float info[4] = { 1.0f / (float)w, 1.0f / (float)h, BLOOM_STRENGTH, 0.0f };
    SDL_PushGPUFragmentUniformData(cmd, 0, info, sizeof info);
    SDL_GPUTextureSamplerBinding b[2] = { { g->scene, g->clamped }, { g->bloom[0], g->clamped } };
    SDL_BindGPUFragmentSamplers(pass, 0, b, 2);
    SDL_DrawGPUPrimitives(pass, 3, 1, 0, 0);
    SDL_EndGPURenderPass(pass);
}

// A frame: cleared to `clear` (RGBA, 0–1), the camera `camera` (view 16, projection 16, eye 3),
// the file's lights `lights` (LIGHT_FLOATS, mesh.frag's `Lights` but its harmonics; NULL for the
// viewer's own; its third float 1 to light by the environment, where one was given),
// A model pass begun on `colors` (the frame and its glow) and `depth`, the frame's uniforms
// pushed and the joints and instances bound.
static SDL_GPURenderPass *begin_model_pass(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, SDL_GPUColorTargetInfo *colors,
                                           SDL_GPUDepthStencilTargetInfo *depth, const float *camera,
                                           const float *light_block, Uint32 light_bytes, const float *frame_info,
                                           Uint32 frame_bytes) {
    SDL_GPURenderPass *pass = SDL_BeginGPURenderPass(cmd, colors, 2, depth);
    SDL_PushGPUVertexUniformData(cmd, 0, camera, 32 * sizeof(float));
    SDL_PushGPUFragmentUniformData(cmd, 1, light_block, light_bytes);
    SDL_PushGPUFragmentUniformData(cmd, 2, frame_info, frame_bytes);
    SDL_GPUBuffer *storage[2] = { g->joints, g->instances };
    SDL_BindGPUVertexStorageBuffers(pass, 0, storage, 2);
    return pass;
}

// The environment drawn behind the model, scaled by `exposure`.
static void draw_sky(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, SDL_GPURenderPass *pass, const float *camera,
                     float exposure) {
    // The environment behind: each pixel's direction through the inverse of the view's
    // rotation and the projection's scales, from level 0 (a level down, GGX's long tail
    // spreads a bright window across the room).
    float sky[20];
    memcpy(sky, camera, 16 * sizeof(float));
    sky[16] = 1.0f / camera[16];
    sky[17] = 1.0f / camera[21];
    sky[18] = 0.0f;
    sky[19] = exposure;
    SDL_BindGPUGraphicsPipeline(pass, g->sky);
    SDL_PushGPUFragmentUniformData(cmd, 0, sky, sizeof sky);
    SDL_GPUTextureSamplerBinding b = { g->env, g->env_sampler };
    SDL_BindGPUFragmentSamplers(pass, 0, &b, 1);
    SDL_DrawGPUPrimitives(pass, 3, 1, 0, 0);
}

// The frame drawn so far copied into `behind` and mipmapped, for transmissive draws to refract.
static void copy_behind(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, Uint32 sw, Uint32 sh) {
    SDL_GPUBlitInfo copy = {
        .source = { .texture = g->scene, .w = sw, .h = sh },
        .destination = { .texture = g->behind, .w = sw, .h = sh },
        .load_op = SDL_GPU_LOADOP_DONT_CARE,
        .filter = SDL_GPU_FILTER_NEAREST,
    };
    SDL_BlitGPUTexture(cmd, &copy);
    SDL_GenerateMipmapsForGPUTexture(cmd, g->behind);
}

// One draw (DRAW_FLOATS at `f`, DRAW_INTS at `n`) into `pass`; `refracts` reads `behind`.
// `bound` is the pipeline bound last, kept across draws.
static void draw_one(LyraGpu3d *g, SDL_GPUCommandBuffer *cmd, SDL_GPURenderPass *pass, const float *f,
                     const int64_t *n, const float *camera, bool refracts, bool env_lit, int *bound) {
    if (n[0] < 0 || n[0] >= g->mesh_count || !g->meshes[n[0]].vertices) return;
    struct Mesh *mesh = &g->meshes[n[0]];
    int64_t instances = n[DRAW_INSTANCES];
    if (instances < 0) return;
    if (instances > 0 &&
        (n[DRAW_FIRST_INSTANCE] < 0 || n[DRAW_FIRST_INSTANCE] > g->instance_count - instances))
        return;
    int64_t flags = n[6];
    int which = ((flags & FLAG_BLEND) ? 1 : 0) | ((flags & FLAG_DOUBLE_SIDED) ? 0 : 2) |
                ((flags & FLAG_MIRRORED) ? 4 : 0) |
                ((flags & FLAG_POINTS) ? 2 * SIDES : (flags & FLAG_LINES) ? SIDES : 0);
    if (which != *bound) {
        SDL_BindGPUGraphicsPipeline(pass, g->pipelines[which]);
        *bound = which;
    }
    float draw[36];
    memcpy(draw, f, 32 * sizeof(float));
    draw[32] = (float)n[7];
    draw[33] = (flags & FLAG_SKINNED) ? 1.0f : 0.0f;
    draw[34] = g->point_size;
    draw[35] = instances > 0 ? (float)n[DRAW_FIRST_INSTANCE] : -1.0f;
    SDL_PushGPUVertexUniformData(cmd, 1, draw, sizeof draw);
    float material[MATERIAL_FLOATS + 4];
    memcpy(material, f + 32, MATERIAL_FLOATS * sizeof(float));
    material[MATERIAL_FLOATS] = camera[32];
    material[MATERIAL_FLOATS + 1] = camera[33];
    material[MATERIAL_FLOATS + 2] = camera[34];
    material[MATERIAL_FLOATS + 3] = 1.0f;
    if (refracts) {
        // The volume's thickness is in the mesh's units: scaled as the draw scales it.
        float scale = 0.0f;
        for (int c = 0; c < 3; c++)
            scale += sqrtf(f[c * 4] * f[c * 4] + f[c * 4 + 1] * f[c * 4 + 1] + f[c * 4 + 2] * f[c * 4 + 2]);
        material[MATERIAL_THICKNESS] *= scale / 3.0f;
        material[MATERIAL_FLAGS] += 4.0f;
    }
    SDL_PushGPUFragmentUniformData(cmd, 0, material, sizeof material);
    SDL_GPUTextureSamplerBinding bindings[SAMPLERS];
    for (int s = 0; s < SLOTS; s++) {
        int64_t t = n[1 + s];
        if (t >= 0 && t < g->texture_count && g->textures[t].texture) {
            bindings[s] = (SDL_GPUTextureSamplerBinding){ g->textures[t].texture, g->textures[t].sampler };
        } else {
            bindings[s] = (SDL_GPUTextureSamplerBinding){ s == 2 ? g->flat : g->white, g->plain };
        }
    }
    for (int u = 0; u < UNITS; u++) {
        int64_t t = n[DRAW_UNITS + u];
        if (t >= 0 && t < g->texture_count && g->textures[t].texture) {
            bindings[SLOTS + u] = (SDL_GPUTextureSamplerBinding){ g->textures[t].texture, g->textures[t].sampler };
        } else {
            bindings[SLOTS + u] = (SDL_GPUTextureSamplerBinding){ g->white, g->plain };
        }
    }
    bindings[SLOTS + UNITS] = (SDL_GPUTextureSamplerBinding){ refracts ? g->behind : g->white, g->clamped };
    bindings[SLOTS + UNITS + 1] = (SDL_GPUTextureSamplerBinding){ env_lit ? g->env : g->white, g->env_sampler };
    SDL_BindGPUFragmentSamplers(pass, 0, bindings, SAMPLERS);
    SDL_GPUBufferBinding vb = { .buffer = mesh->vertices };
    SDL_BindGPUVertexBuffers(pass, 0, &vb, 1);
    SDL_GPUBufferBinding ib = { .buffer = mesh->indices };
    SDL_BindGPUIndexBuffer(pass, &ib, SDL_GPU_INDEXELEMENTSIZE_32BIT);
    SDL_DrawGPUIndexedPrimitives(pass, mesh->index_count, instances > 0 ? (Uint32)instances : 1, 0, 0, 0);
}

// `count` draws (DRAW_FLOATS and DRAW_INTS each) with `joints` (16 floats each) for the skinned
// ones and `instances` (INSTANCE_FLOATS each) for the instanced, drawn in order, shown. False
// when nothing could be drawn (the window hidden).
bool lyra_gpu3d_frame(LyraGpu3d *g, const float *clear, const float *camera, const float *lights,
                      const float *draws, const int64_t *ints, int64_t count, const float *joints,
                      int64_t joint_count, const float *instances, int64_t instance_count) {
    SDL_GPUCommandBuffer *cmd = SDL_AcquireGPUCommandBuffer(g->device);
    if (!cmd) return false;
    SDL_GPUTexture *swapchain = NULL;
    Uint32 sw = 0, sh = 0;
    if (!SDL_WaitAndAcquireGPUSwapchainTexture(cmd, g->window, &swapchain, &sw, &sh) || !swapchain) {
        SDL_CancelGPUCommandBuffer(cmd);
        return false;
    }
    ensure_targets(g, (int)sw, (int)sh);
    g->instance_count = instance_count;
    Uint32 jbytes = (Uint32)(joint_count * 16 * sizeof(float));
    Uint32 ibytes = (Uint32)(instance_count * INSTANCE_FLOATS * sizeof(float));
    if (!ensure_storage(g, &g->joints, &g->joint_bytes, jbytes) ||
        !ensure_storage(g, &g->instances, &g->instance_bytes, ibytes)) {
        SDL_CancelGPUCommandBuffer(cmd);
        return false;
    }
    upload(g, cmd, g->joints, joints, jbytes);
    upload(g, cmd, g->instances, instances, ibytes);
    bool msaa = g->color != NULL;
    // A frame with a transmissive draw is drawn in two passes: the opaque draws, kept (and their
    // depth), copied into `behind` and mipmapped; then the rest over them. Without one, one pass.
    bool transmits = false;
    for (int64_t k = 0; k < count && g->behind; k++)
        if (ints[k * DRAW_INTS + 6] & FLAG_TRANSMIT) transmits = true;
    SDL_GPUColorTargetInfo color = {
        .texture = msaa ? g->color : g->scene,
        .clear_color = { clear[0], clear[1], clear[2], clear[3] },
        .load_op = SDL_GPU_LOADOP_CLEAR,
        .store_op = msaa ? (transmits ? SDL_GPU_STOREOP_RESOLVE_AND_STORE : SDL_GPU_STOREOP_RESOLVE)
                         : SDL_GPU_STOREOP_STORE,
        .resolve_texture = msaa ? g->scene : NULL,
    };
    // The glow beside it, cleared to none, resolved and kept as the colour is.
    SDL_GPUColorTargetInfo colors[2] = { color, color };
    colors[1].texture = msaa ? g->glow_color : g->glow;
    colors[1].clear_color = (SDL_FColor){ 0.0f, 0.0f, 0.0f, 0.0f };
    colors[1].resolve_texture = msaa ? g->glow : NULL;
    // Whether any material gives more light than the screen shows, and so glows.
    bool glows = false;
    for (int64_t k = 0; k < count; k++) {
        const float *e = draws + k * DRAW_FLOATS + 32 + MATERIAL_EMISSIVE;
        float peak = fmaxf(e[0], fmaxf(e[1], e[2]));
        if (peak * e[3] > 1.0f) glows = true;
    }
    glows = glows && g->glow && g->final && g->bloom_count > 0 && g->bloom_down && g->bloom_up && g->composite;
    SDL_GPUDepthStencilTargetInfo depth = {
        .texture = g->depth, .clear_depth = 1.0f,
        .load_op = SDL_GPU_LOADOP_CLEAR, .store_op = transmits ? SDL_GPU_STOREOP_STORE : SDL_GPU_STOREOP_DONT_CARE,
        .stencil_load_op = SDL_GPU_LOADOP_DONT_CARE, .stencil_store_op = SDL_GPU_STOREOP_DONT_CARE,
    };
    // The file's lights, the same for every draw; none (and the viewer's own) when not given;
    // the environment's levels and harmonics after them, where it lights the frame.
    float light_block[LIGHT_BLOCK] = { 0 };
    if (lights) memcpy(light_block, lights, LIGHT_FLOATS * sizeof(float));
    bool env_lit = g->env && light_block[2] > 0.5f;
    light_block[2] = env_lit ? 1.0f : 0.0f;
    light_block[3] = env_lit ? (float)g->env_levels : 0.0f;
    if (env_lit) memcpy(light_block + LIGHT_FLOATS, g->sh, sizeof g->sh);
    // mesh.frag's `Frame`: the projection times the view, to find where a refracted ray leaves
    // on the screen; the frame's size and `behind`'s levels.
    float frame_info[20];
    for (int c = 0; c < 4; c++)
        for (int r = 0; r < 4; r++) {
            float sum = 0.0f;
            for (int k = 0; k < 4; k++) sum += camera[16 + k * 4 + r] * camera[c * 4 + k];
            frame_info[c * 4 + r] = sum;
        }
    frame_info[16] = (float)sw;
    frame_info[17] = (float)sh;
    frame_info[18] = (float)g->behind_levels;
    // The environment's light, and the backdrop, scaled by its exposure.
    float exposure = env_lit ? g->env_exposure * exp2f(g->exposure_stops) : 1.0f;
    frame_info[19] = exposure;
    // A frame with a transmissive draw and a blended one is drawn twice, as the Khronos sample
    // viewer does: first the opaque and blended draws alone, copied into `behind` for the
    // transmissive ones to refract — so a blended pane is seen through glass — then the frame,
    // every draw in order. Drawn once, the blended ones came after the copy, and went missing
    // from behind glass (TransmissionOrderTest's top row).
    bool blends_behind = false;
    for (int64_t k = 0; k < count && transmits; k++)
        if (ints[k * DRAW_INTS + 6] & FLAG_BLEND) blends_behind = true;
    bool copied = false;
    if (blends_behind) {
        SDL_GPUColorTargetInfo backdrop[2] = { colors[0], colors[1] };
        for (int t = 0; t < 2; t++) backdrop[t].store_op = msaa ? SDL_GPU_STOREOP_RESOLVE : SDL_GPU_STOREOP_STORE;
        SDL_GPUDepthStencilTargetInfo backdrop_depth = depth;
        backdrop_depth.store_op = SDL_GPU_STOREOP_DONT_CARE;
        SDL_GPURenderPass *pass = begin_model_pass(g, cmd, backdrop, &backdrop_depth, camera, light_block,
                                                   sizeof light_block, frame_info, sizeof frame_info);
        if (env_lit && g->sky) draw_sky(g, cmd, pass, camera, exposure);
        int bound = -1;
        for (int64_t k = 0; k < count; k++)
            if (!(ints[k * DRAW_INTS + 6] & FLAG_TRANSMIT))
                draw_one(g, cmd, pass, draws + k * DRAW_FLOATS, ints + k * DRAW_INTS, camera, false, env_lit, &bound);
        SDL_EndGPURenderPass(pass);
        copy_behind(g, cmd, sw, sh);
        copied = true;
        for (int t = 0; t < 2; t++)
            colors[t].store_op = msaa ? SDL_GPU_STOREOP_RESOLVE : SDL_GPU_STOREOP_STORE;
        depth.store_op = SDL_GPU_STOREOP_DONT_CARE;
    }
    SDL_GPURenderPass *pass = begin_model_pass(g, cmd, colors, &depth, camera, light_block, sizeof light_block,
                                               frame_info, sizeof frame_info);
    if (env_lit && g->sky) draw_sky(g, cmd, pass, camera, exposure);
    int bound = -1;
    for (int64_t k = 0; k < count; k++) {
        bool refracts = transmits && (ints[k * DRAW_INTS + 6] & FLAG_TRANSMIT);
        if (refracts && !copied) {
            SDL_EndGPURenderPass(pass);
            copy_behind(g, cmd, sw, sh);
            for (int t = 0; t < 2; t++) {
                colors[t].load_op = SDL_GPU_LOADOP_LOAD;
                colors[t].store_op = msaa ? SDL_GPU_STOREOP_RESOLVE : SDL_GPU_STOREOP_STORE;
            }
            depth.load_op = SDL_GPU_LOADOP_LOAD;
            depth.store_op = SDL_GPU_STOREOP_DONT_CARE;
            pass = begin_model_pass(g, cmd, colors, &depth, camera, light_block, sizeof light_block, frame_info,
                                    sizeof frame_info);
            bound = -1;
            copied = true;
        }
        draw_one(g, cmd, pass, draws + k * DRAW_FLOATS, ints + k * DRAW_INTS, camera, refracts, env_lit, &bound);
    }
    SDL_EndGPURenderPass(pass);
    SDL_GPUTexture *shown = g->scene;
    if (glows) {
        bloom(g, cmd, (int)sw, (int)sh);
        shown = g->final;
    }
    SDL_GPUBlitInfo blit = {
        .source = { .texture = shown, .w = sw, .h = sh },
        .destination = { .texture = swapchain, .w = sw, .h = sh },
        .load_op = SDL_GPU_LOADOP_DONT_CARE,
        .filter = SDL_GPU_FILTER_NEAREST,
    };
    SDL_BlitGPUTexture(cmd, &blit);
    if (!g->keep) return SDL_SubmitGPUCommandBuffer(cmd);
    Uint32 size = sw * sh * 4;
    SDL_GPUTransferBufferCreateInfo tinfo = { .usage = SDL_GPU_TRANSFERBUFFERUSAGE_DOWNLOAD, .size = size };
    SDL_GPUTransferBuffer *down = SDL_CreateGPUTransferBuffer(g->device, &tinfo);
    SDL_GPUCopyPass *copy = SDL_BeginGPUCopyPass(cmd);
    SDL_GPUTextureRegion src = { .texture = shown, .w = sw, .h = sh, .d = 1 };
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

void lyra_gpu3d_keep_frames(LyraGpu3d *g, bool keep) { g->keep = keep; }

bool lyra_gpu3d_read(LyraGpu3d *g, uint32_t *out, int64_t cap, int64_t *w, int64_t *h) {
    if (!g->kept) return false;
    *w = g->kept_w;
    *h = g->kept_h;
    int64_t n = (int64_t)g->kept_w * g->kept_h;
    if (n > cap) n = cap;
    memcpy(out, g->kept, (size_t)n * 4);
    return true;
}

// The name of the driver SDL chose ("metal", "vulkan"), for a viewer to say.
const char *lyra_gpu3d_driver(LyraGpu3d *g) { return SDL_GetGPUDeviceDriver(g->device); }
