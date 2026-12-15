"""
Blender 5.2 LTS Python script to build and render the 45-second Spore launch film
(1920x1080, 30fps, 1350 frames, H.264 MP4) with clean SpaceX / Apple Pro
architectural cinematography:
  - Deep obsidian space stage with curved orbital horizon & subtle atmospheric rim
  - Machined dark-titanium chamfered OLED display monolith (zero gimmicks, zero glare)
  - Real Spore TUI & CLI workflows as the undisputed hero across all 6 acts
  - Smooth low-angle silhouette reveal, deliberate dolly-ins, and monumental finale

Run preview keyframes (~20s):
  $env:SPORE_PREVIEW_ONLY="1"; blender --background --python build_launch_video.py

Run full 45s 1080p MP4 render (~5 min on RX 7800 XT):
  blender --background --python build_launch_video.py
"""

import math
import os
import random
import bpy
from mathutils import Vector, Euler

MEDIA_DIR = os.path.dirname(os.path.abspath(__file__))
FRAMES_DIR = os.path.join(MEDIA_DIR, "frames")
HUD_DIR = os.path.join(MEDIA_DIR, "hud")
OUT_BLEND = os.path.join(MEDIA_DIR, "spore-launch.blend")
OUT_MP4 = os.path.join(MEDIA_DIR, "spore-launch-45s.mp4")

FPS = 30
TOTAL_FRAMES = 1350
FLOOR_Z = -1.92

# Refined architectural palette (minimalist SpaceX obsidian + hairline emerald)
COL_MINT = (0.04, 0.85, 0.44, 1.0)
COL_ICE = (0.55, 0.92, 1.00, 1.0)
COL_ATMOSPHERE = (0.04, 0.65, 0.45, 1.0)


def clear_scene():
    bpy.ops.wm.read_factory_settings(use_empty=True)


def get_fcurves(anim_data):
    if not anim_data or not anim_data.action:
        return []
    act = anim_data.action
    fcurves = []
    if hasattr(act, "fcurves") and act.fcurves:
        fcurves = list(act.fcurves)
    elif hasattr(act, "layers"):
        for layer in act.layers:
            for strip in layer.strips:
                for bag in strip.channelbags:
                    fcurves.extend(bag.fcurves)
    return fcurves


def set_bezier(obj):
    if not obj or not obj.animation_data:
        return
    for fc in get_fcurves(obj.animation_data):
        for kp in fc.keyframe_points:
            kp.interpolation = "BEZIER"
            kp.handle_left_type = "AUTO_CLAMPED"
            kp.handle_right_type = "AUTO_CLAMPED"


def make_emission_mat(name, color, strength=2.0):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    nt = mat.node_tree
    nt.nodes.clear()
    out = nt.nodes.new("ShaderNodeOutputMaterial")
    em = nt.nodes.new("ShaderNodeEmission")
    em.inputs["Color"].default_value = color
    em.inputs["Strength"].default_value = strength
    nt.links.new(em.outputs["Emission"], out.inputs["Surface"])
    return mat


def make_metal_mat(name, base_col, metallic=0.92, roughness=0.20, coat=0.35):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    bsdf = mat.node_tree.nodes.get("Principled BSDF")
    bsdf.inputs["Base Color"].default_value = base_col
    bsdf.inputs["Metallic"].default_value = metallic
    bsdf.inputs["Roughness"].default_value = roughness
    if "Coat Weight" in bsdf.inputs:
        bsdf.inputs["Coat Weight"].default_value = coat
    return mat


def setup_world_and_render():
    scene = bpy.context.scene
    scene.render.engine = "BLENDER_EEVEE"
    scene.frame_start = 1
    scene.frame_end = TOTAL_FRAMES
    scene.render.fps = FPS
    scene.render.resolution_x = 2560
    scene.render.resolution_y = 1440
    scene.render.resolution_percentage = 100
    # Film-grade shadow dithering eliminates 8-bit dark-gradient banding & blocky blacks
    scene.render.dither_intensity = 1.5

    if hasattr(scene.eevee, "taa_render_samples"):
        scene.eevee.taa_render_samples = 36
    if hasattr(scene.eevee, "use_raytracing"):
        scene.eevee.use_raytracing = True

    # AgX clean high-contrast tone curve
    try:
        scene.view_settings.look = "AgX - Medium High Contrast"
    except Exception:
        pass

    img_set = scene.render.image_settings
    if hasattr(img_set, "media_type"):
        img_set.media_type = "VIDEO"
    else:
        img_set.file_format = "FFMPEG"
    scene.render.ffmpeg.format = "MPEG4"
    scene.render.ffmpeg.codec = "H264"
    # Visually lossless H.264 mastering so dark obsidian reflections have ZERO macroblocking!
    scene.render.ffmpeg.constant_rate_factor = "PERC_LOSSLESS"
    scene.render.ffmpeg.ffmpeg_preset = "BEST"
    scene.render.ffmpeg.gopsize = 15
    scene.render.filepath = OUT_MP4

    # Deep space obsidian void
    world = bpy.data.worlds.new("SpaceWorld")
    scene.world = world
    world.use_nodes = True
    bg = world.node_tree.nodes.get("Background")
    if bg:
        bg.inputs["Color"].default_value = (0.0018, 0.0036, 0.0032, 1.0)
        bg.inputs["Strength"].default_value = 0.7

    # Subtle, ultra-refined cinema Bloom (only catches real bright speculars & horizon limb)
    try:
        ng = bpy.data.node_groups.new("SporeCompositor", "CompositorNodeTree")
        ng.interface.new_socket(name="Image", in_out="OUTPUT", socket_type="NodeSocketColor")
        rl = ng.nodes.new("CompositorNodeRLayers")
        glare = ng.nodes.new("CompositorNodeGlare")
        if "Type" in glare.inputs:
            glare.inputs["Type"].default_value = "Bloom"
        if "Quality" in glare.inputs:
            glare.inputs["Quality"].default_value = "High"
        if "Threshold" in glare.inputs:
            glare.inputs["Threshold"].default_value = 1.65
        if "Strength" in glare.inputs:
            glare.inputs["Strength"].default_value = 0.22
        if "Size" in glare.inputs:
            glare.inputs["Size"].default_value = 0.78
        out_n = ng.nodes.new("NodeGroupOutput")
        ng.links.new(rl.outputs["Image"], glare.inputs["Image"])
        ng.links.new(glare.outputs["Image"], out_n.inputs["Image"])
        scene.compositing_node_group = ng
    except Exception as exc:
        print(f"[warn] compositor bloom skipped: {exc}")


def build_orbital_stage_and_lights():
    # 1. Silky brushed dark-obsidian stage floor (cleaner mirror-brushed reflection, zero banding)
    bpy.ops.mesh.primitive_plane_add(size=36.0, location=(0.0, 4.0, FLOOR_Z))
    floor = bpy.context.active_object
    floor.name = "ObsidianFloor"
    floor_mat = make_metal_mat("ObsidianFloorMat", (0.002, 0.0038, 0.0034, 1.0), metallic=0.72, roughness=0.20, coat=0.30)
    floor.data.materials.append(floor_mat)

    # 2. True wide SpaceX Orbital Horizon Limb: massive 140m planetary arc spanning
    #    seamlessly edge-to-edge across the entire 16:9 frame LOW behind the monolith
    bpy.ops.mesh.primitive_uv_sphere_add(segments=192, ring_count=96, radius=140.0, location=(0.0, 48.0, -141.55))
    planet = bpy.context.active_object
    planet.name = "OrbitalHorizon"
    bpy.ops.object.shade_smooth()

    pmat = bpy.data.materials.new("OrbitalHorizonMat")
    pmat.use_nodes = True
    nt = pmat.node_tree
    nt.nodes.clear()
    out = nt.nodes.new("ShaderNodeOutputMaterial")
    bsdf = nt.nodes.new("ShaderNodeBsdfPrincipled")
    bsdf.inputs["Base Color"].default_value = (0.0, 0.0, 0.0, 1.0)
    bsdf.inputs["Roughness"].default_value = 1.0

    # Pure subtle teal-emerald atmospheric edge glow (never blinding white)
    lw = nt.nodes.new("ShaderNodeLayerWeight")
    lw.inputs["Blend"].default_value = 0.09
    ramp = nt.nodes.new("ShaderNodeValToRGB")
    ramp.color_ramp.elements[0].position = 0.72
    ramp.color_ramp.elements[0].color = (0.0, 0.0, 0.0, 1.0)
    e1 = ramp.color_ramp.elements.new(0.90)
    e1.color = (0.01, 0.24, 0.18, 1.0)
    ramp.color_ramp.elements[1].position = 1.0
    ramp.color_ramp.elements[1].color = (0.12, 0.75, 0.56, 1.0)

    nt.links.new(lw.outputs["Facing"], ramp.inputs["Fac"])
    nt.links.new(ramp.outputs["Color"], bsdf.inputs["Emission Color"])
    if "Emission Strength" in bsdf.inputs:
        bsdf.inputs["Emission Strength"].default_value = 1.45
    nt.links.new(bsdf.outputs["BSDF"], out.inputs["Surface"])
    planet.data.materials.append(pmat)

    # 3. Clean soft round DISK studio lights (zero harsh square light reflections on floor!)
    bpy.ops.object.light_add(type="AREA", location=(-4.8, -3.0, 4.6))
    l1 = bpy.context.active_object
    l1.name = "StudioKeyWhite"
    l1.data.shape = "DISK"
    l1.data.energy = 240.0
    l1.data.color = (0.88, 0.96, 0.95)
    l1.data.size = 4.5
    l1.rotation_euler = Euler((math.radians(50), 0, math.radians(-42)), "XYZ")

    bpy.ops.object.light_add(type="AREA", location=(5.4, 2.2, 3.2))
    l2 = bpy.context.active_object
    l2.name = "RimEmerald"
    l2.data.shape = "DISK"
    l2.data.energy = 280.0
    l2.data.color = (0.28, 1.0, 0.76)
    l2.data.size = 3.6
    l2.rotation_euler = Euler((math.radians(60), 0, math.radians(122)), "XYZ")

    bpy.ops.object.light_add(type="AREA", location=(-5.2, 2.8, 2.6))
    l3 = bpy.context.active_object
    l3.name = "RimSteel"
    l3.data.shape = "DISK"
    l3.data.energy = 175.0
    l3.data.color = (0.65, 0.88, 1.0)
    l3.data.size = 4.0
    l3.rotation_euler = Euler((math.radians(64), 0, math.radians(-124)), "XYZ")


def build_subtle_starfield():
    """Sparse, calm high-altitude starlight / distant orbital points (zero carnival confetti)."""
    rng = random.Random(777)
    mat_star_w = make_emission_mat("StarWhite", (0.82, 0.92, 0.90, 1.0), 1.8)
    mat_star_e = make_emission_mat("StarEmerald", (0.25, 0.92, 0.68, 1.0), 2.1)

    # Slightly raise typography & keep stars above orbital limb
    for i in range(65):
        x = rng.uniform(-16.0, 16.0)
        y = rng.uniform(10.0, 24.0)
        z = rng.uniform(0.4, 7.8)
        r = rng.uniform(0.010, 0.020)
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=1, radius=r, location=(x, y, z))
        st = bpy.context.active_object
        st.name = f"Star_{i:02d}"
        st.data.materials.append(mat_star_w if i % 4 != 0 else mat_star_e)


def build_titanium_monolith():
    """
    Sleek machined dark-anodized titanium & glare-free OLED glass monolith display.
    Looks like a real SpaceX flight hardware display / Apple Pro studio monitor.
    """
    root = bpy.data.objects.new("TerminalRig", None)
    bpy.context.collection.objects.link(root)

    term_w = 3.96
    term_h = 2.31

    # 1. Precision-machined dark-anodized titanium outer unibody chassis
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0.0, 0.075, 0.0))
    chassis = bpy.context.active_object
    chassis.name = "TitaniumChassis"
    chassis.scale = (term_w + 0.16, 0.11, term_h + 0.16)
    bpy.ops.object.transform_apply(scale=True)
    bev = chassis.modifiers.new("Bevel", "BEVEL")
    bev.width = 0.032
    bev.segments = 5
    bpy.ops.object.shade_smooth()
    chassis.data.materials.append(
        make_metal_mat("AnodizedTitaniumMat", (0.022, 0.028, 0.026, 1.0), metallic=0.94, roughness=0.22, coat=0.45)
    )
    chassis.parent = root

    # 2. Brushed silver-titanium precision outer chamfer trim ring (catches cinema rim light!)
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0.0, 0.032, 0.0))
    trim = bpy.context.active_object
    trim.name = "TitaniumEdgeTrim"
    trim.scale = (term_w + 0.172, 0.018, term_h + 0.172)
    bpy.ops.object.transform_apply(scale=True)
    tbev = trim.modifiers.new("Bevel", "BEVEL")
    tbev.width = 0.016
    tbev.segments = 4
    bpy.ops.object.shade_smooth()
    trim.data.materials.append(
        make_metal_mat("BrushedTrimMat", (0.28, 0.34, 0.32, 1.0), metallic=0.98, roughness=0.18, coat=0.6)
    )
    trim.parent = root

    # 3. Ultra-refined hairline emerald accent slit along the outer perimeter (1.4 strength — subtle!)
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0.0, 0.055, 0.0))
    slit = bpy.context.active_object
    slit.name = "HairlineAccentSlit"
    slit.scale = (term_w + 0.178, 0.008, term_h + 0.178)
    bpy.ops.object.transform_apply(scale=True)
    sbev = slit.modifiers.new("Bevel", "BEVEL")
    sbev.width = 0.015
    sbev.segments = 3
    slit.data.materials.append(make_emission_mat("HairlineSlitMat", COL_MINT, 1.55))
    slit.parent = root

    # 4. Pitch-black glare-free OLED 2K screen running real Spore TUI/CLI sequences
    bpy.ops.mesh.primitive_plane_add(size=1.0, location=(0.0, 0.016, 0.0), rotation=(math.radians(90), 0, 0))
    screen = bpy.context.active_object
    screen.name = "TerminalScreen"
    screen.scale = (term_w, term_h, 1.0)
    bpy.ops.object.transform_apply(scale=True)
    screen.parent = root

    first_frame = os.path.join(FRAMES_DIR, "screen_0001.png")
    img = bpy.data.images.load(first_frame)
    img.source = "SEQUENCE"

    mat = bpy.data.materials.new("TerminalScreenMat")
    mat.use_nodes = True
    nt = mat.node_tree
    nt.nodes.clear()
    out = nt.nodes.new("ShaderNodeOutputMaterial")
    em = nt.nodes.new("ShaderNodeEmission")
    em.inputs["Strength"].default_value = 1.02

    tex = nt.nodes.new("ShaderNodeTexImage")
    tex.image = img
    tex.image_user.frame_duration = TOTAL_FRAMES
    tex.image_user.frame_start = 1
    tex.image_user.frame_offset = 0
    tex.image_user.use_auto_refresh = True
    tex.extension = "CLIP"

    nt.links.new(tex.outputs["Color"], em.inputs["Color"])
    nt.links.new(em.outputs["Emission"], out.inputs["Surface"])
    screen.data.materials.append(mat)

    # Animate screen emission brightness: dim dark glass during Act 1 silhouette cold open & Act 6 finale,
    # crisp 1.02 luminance throughout Acts 2-5 TUI usage!
    em_keys = [
        (1,    0.00),
        (235,  0.00),
        (268,  1.02),
        (1152, 1.02),
        (1182, 0.00),
        (1350, 0.00),
    ]
    for f, val in em_keys:
        em.inputs["Strength"].default_value = val
        em.inputs["Strength"].keyframe_insert("default_value", frame=f)
    for fc in get_fcurves(nt.animation_data):
        for kp in fc.keyframe_points:
            kp.interpolation = "BEZIER"
            kp.handle_left_type = "AUTO_CLAMPED"
            kp.handle_right_type = "AUTO_CLAMPED"

    # SpaceX-grade dramatic monolith motion:
    # Act 1: Sleek low edge-on architectural silhouette gliding slowly above the orbital horizon
    # Acts 2-5: Rotates smoothly into crisp front-center hero presentation with subtle living parallax
    # Act 6: Glides down and turns back into dramatic edge-on titanium silhouette beneath SPORE wordmark
    kf_pos = [
        (1,    (0.0,  2.4, -1.65), (math.radians(78), 0.0, math.radians(-26))),
        (135,  (0.0,  2.1, -1.55), (math.radians(72), 0.0, math.radians(-16))),
        (238,  (0.0,  1.6, -1.35), (math.radians(62), 0.0, math.radians(-8))),
        # Smooth rise & rotation into heroic front-on display for real TUI showcase
        (278,  (0.0,  0.0,  0.06), (math.radians(0.5), 0.0, math.radians(3.2))),
        (478,  (0.0,  0.0,  0.08), (math.radians(-0.3), 0.0, math.radians(-2.4))),
        (600,  (0.0,  0.0,  0.06), (math.radians(0.0), 0.0, math.radians(1.0))),
        (734,  (0.0,  0.0,  0.08), (math.radians(0.3), 0.0, math.radians(-1.8))),
        (960,  (0.0,  0.0,  0.07), (math.radians(-0.3), 0.0, math.radians(2.4))),
        (1152, (0.0,  0.0,  0.06), (math.radians(0.2), 0.0, math.radians(-2.0))),
        # Graceful tilt & descent back into monolithic silhouette under the Finale wordmark
        (1196, (0.0,  2.2, -1.52), (math.radians(72), 0.0, math.radians(14))),
        (1350, (0.0,  2.8, -1.68), (math.radians(80), 0.0, math.radians(24))),
    ]
    for f, loc, rot in kf_pos:
        root.location = loc
        root.rotation_euler = Euler(rot, "XYZ")
        root.keyframe_insert("location", frame=f)
        root.keyframe_insert("rotation_euler", frame=f)
    set_bezier(root)
    return root


def add_hud_plane(name, png_path, cam, fade_keys):
    """Camera-locked 16:9 transparent RGBA editorial HUD plane strictly in front of 3D scene."""
    d = 0.55
    w = d * (36.0 / 50.0)
    h = w * (9.0 / 16.0)

    bpy.ops.mesh.primitive_plane_add(size=1.0, location=(0.0, 0.0, 0.0))
    plane = bpy.context.active_object
    plane.name = name
    plane.scale = (w, h, 1.0)
    bpy.ops.object.transform_apply(scale=True)
    plane.parent = cam
    plane.matrix_parent_inverse.identity()
    plane.location = (0.0, 0.0, -d)
    plane.rotation_euler = (0.0, 0.0, 0.0)
    plane.visible_shadow = False
    plane.visible_diffuse = False
    plane.visible_glossy = False

    img = bpy.data.images.load(png_path)
    mat = bpy.data.materials.new(name + "_Mat")
    mat.use_nodes = True
    if hasattr(mat, "surface_render_method"):
        mat.surface_render_method = "BLENDED"
    elif hasattr(mat, "blend_method"):
        mat.blend_method = "BLEND"
    nt = mat.node_tree
    nt.nodes.clear()

    out = nt.nodes.new("ShaderNodeOutputMaterial")
    mix = nt.nodes.new("ShaderNodeMixShader")
    trans = nt.nodes.new("ShaderNodeBsdfTransparent")
    em = nt.nodes.new("ShaderNodeEmission")
    em.inputs["Strength"].default_value = 1.08
    tex = nt.nodes.new("ShaderNodeTexImage")
    tex.image = img
    tex.extension = "CLIP"

    mult = nt.nodes.new("ShaderNodeMath")
    mult.operation = "MULTIPLY"
    mult.inputs[1].default_value = 0.0

    nt.links.new(tex.outputs["Color"], em.inputs["Color"])
    nt.links.new(tex.outputs["Alpha"], mult.inputs[0])
    nt.links.new(mult.outputs["Value"], mix.inputs["Fac"])
    nt.links.new(trans.outputs["BSDF"], mix.inputs[1])
    nt.links.new(em.outputs["Emission"], mix.inputs["MIS" if False else 2])
    nt.links.new(mix.outputs["Shader"], out.inputs["Surface"])

    plane.data.materials.append(mat)

    for f, val in fade_keys:
        mult.inputs[1].default_value = val
        mult.inputs[1].keyframe_insert(data_path="default_value", frame=f)

    for fc in get_fcurves(nt.animation_data):
        for kp in fc.keyframe_points:
            kp.interpolation = "BEZIER"
            kp.handle_left_type = "AUTO_CLAMPED"
            kp.handle_right_type = "AUTO_CLAMPED"

    return plane


def build_camera_and_huds():
    bpy.ops.object.camera_add(location=(-1.4, -10.4, 0.35))
    cam = bpy.context.active_object
    cam.name = "MainCamera"
    cam.data.lens = 50.0
    cam.data.sensor_width = 36.0
    cam.data.clip_start = 0.05
    cam.data.clip_end = 300.0
    cam.data.dof.use_dof = False
    bpy.context.scene.camera = cam

    target = bpy.data.objects.new("CamTarget", None)
    bpy.context.collection.objects.link(target)
    tgt_keys = [
        (1,    (0.0, 2.0, -0.35)),
        (240,  (0.0, 1.6, -0.20)),
        (280,  (0.0, 0.0,  0.07)),
        (1152, (0.0, 0.0,  0.07)),
        (1196, (0.0, 2.0, -0.35)),
        (1350, (0.0, 2.2, -0.40)),
    ]
    for f, loc in tgt_keys:
        target.location = loc
        target.keyframe_insert("location", frame=f)
    set_bezier(target)

    track = cam.constraints.new(type="TRACK_TO")
    track.target = target
    track.track_axis = "TRACK_NEGATIVE_Z"
    track.up_axis = "UP_Y"

    # Slow, confident, SpaceX / Apple Pro camera choreography
    cam_keys = [
        # Act 1: Low wide orbital tracking glide over dark horizon & titanium monolith edge
        (1,    (-1.60, -10.80, 0.20)),
        (135,  (-0.55, -10.10, 0.25)),
        (240,  (0.45,  -9.40,  0.22)),
        # Act 2: Clean authoritative reveal of real Spore TUI & Quant Picker
        (280,  (-0.42, -8.05,  0.14)),
        (478,  (0.38,  -7.95,  0.12)),
        # Act 3: Deliberate slow dolly push-in during verified pull + safety scan + auto-seed
        (600,  (0.12,  -7.74,  0.10)),
        (734,  (-0.18, -7.68,  0.10)),
        # Act 4: Confident smooth architectural sweep during Quick Chat + Spore Serve
        (960,  (0.42,  -7.88,  0.14)),
        # Act 5: Smooth counter-sweep during LAN+Global Share & Creators/Fleets
        (1152, (-0.34, -8.02,  0.15)),
        # Act 6: Monumental pull-back over glowing orbital horizon & titanium edge silhouette
        (1198, (0.00,  -9.80,  0.24)),
        (1350, (0.85, -10.90,  0.28)),
    ]
    for f, loc in cam_keys:
        cam.location = loc
        cam.keyframe_insert(data_path="location", frame=f)
    set_bezier(cam)

    # All 7 SpaceX-style editorial transparent HUD plates
    add_hud_plane("HUD_Act1A", os.path.join(HUD_DIR, "hud_act1a.png"), cam, [
        (1, 0.0), (10, 0.0), (28, 1.0), (118, 1.0), (134, 0.0),
    ])
    add_hud_plane("HUD_Act1B", os.path.join(HUD_DIR, "hud_act1b.png"), cam, [
        (1, 0.0), (136, 0.0), (152, 1.0), (236, 1.0), (252, 0.0),
    ])
    add_hud_plane("HUD_Act2", os.path.join(HUD_DIR, "hud_act2.png"), cam, [
        (1, 0.0), (268, 0.0), (284, 1.0), (468, 1.0), (480, 0.0),
    ])
    add_hud_plane("HUD_Act3", os.path.join(HUD_DIR, "hud_act3.png"), cam, [
        (1, 0.0), (484, 0.0), (498, 1.0), (722, 1.0), (735, 0.0),
    ])
    add_hud_plane("HUD_Act4", os.path.join(HUD_DIR, "hud_act4.png"), cam, [
        (1, 0.0), (738, 0.0), (752, 1.0), (948, 1.0), (960, 0.0),
    ])
    add_hud_plane("HUD_Act5", os.path.join(HUD_DIR, "hud_act5.png"), cam, [
        (1, 0.0), (964, 0.0), (978, 1.0), (1146, 1.0), (1162, 0.0),
    ])
    add_hud_plane("HUD_Finale", os.path.join(HUD_DIR, "hud_finale.png"), cam, [
        (1, 0.0), (1178, 0.0), (1202, 1.0), (1350, 1.0),
    ])


def main():
    clear_scene()
    setup_world_and_render()
    build_orbital_stage_and_lights()
    build_subtle_starfield()
    build_titanium_monolith()
    build_camera_and_huds()

    bpy.ops.wm.save_as_mainfile(filepath=OUT_BLEND)
    print(f"[spore-video] Saved Blender project -> {OUT_BLEND}")

    if os.environ.get("SPORE_PREVIEW_ONLY") == "1":
        scene = bpy.context.scene
        if hasattr(scene.render.image_settings, "media_type"):
            scene.render.image_settings.media_type = "IMAGE"
        scene.render.image_settings.file_format = "PNG"
        for f in (65, 700, 1275):
            scene.frame_set(f)
            scene.render.filepath = os.path.join(MEDIA_DIR, f"preview_{f:04d}.png")
            bpy.ops.render.render(write_still=True)
        print("[spore-video] Rendered 3 1440p QHD preview keyframes!")
        return

    print(f"[spore-video] Rendering 1350 frames (45s @ 30fps) -> {OUT_MP4} ...")
    bpy.ops.render.render(animation=True)
    print(f"[spore-video] COMPLETE -> {OUT_MP4}")


if __name__ == "__main__":
    main()
