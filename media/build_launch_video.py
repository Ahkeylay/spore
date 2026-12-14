"""
Blender 5.2 LTS Python script to build and render the 20-second Spore v0.1.0
launch video (1920x1080, 30fps, 600 frames, H.264 MP4) using real Spore TUI/CLI
screen sequences inside a 3D bioluminescent P2P mycelial mesh world.

Run:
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
OUT_MP4 = os.path.join(MEDIA_DIR, "spore-launch-20s.mp4")

FPS = 30
TOTAL_FRAMES = 600

# Spore bioluminescent palette (linear-friendly RGB)
COL_MINT = (0.04, 0.85, 0.42, 1.0)
COL_GLOW = (0.06, 0.92, 1.00, 1.0)
COL_LAV = (0.48, 0.30, 1.00, 1.0)
COL_AMBER = (1.00, 0.65, 0.14, 1.0)


def clear_scene():
    bpy.ops.wm.read_factory_settings(use_empty=True)


def set_bezier(obj):
    if not obj or not obj.animation_data or not obj.animation_data.action:
        return
    act = obj.animation_data.action
    # Blender 5.0+ slotted actions + legacy fcurves fallback
    fcurves = []
    if hasattr(act, "fcurves") and act.fcurves:
        fcurves = list(act.fcurves)
    elif hasattr(act, "layers"):
        for layer in act.layers:
            for strip in layer.strips:
                for bag in strip.channelbags:
                    fcurves.extend(bag.fcurves)
    for fc in fcurves:
        for kp in fc.keyframe_points:
            kp.interpolation = "BEZIER"
            kp.handle_left_type = "AUTO_CLAMPED"
            kp.handle_right_type = "AUTO_CLAMPED"


def make_emission_mat(name, color, strength=3.0):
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


def make_obsidian_mat(name, base_col=(0.008, 0.018, 0.014, 1.0), metallic=0.65, roughness=0.16):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    bsdf = mat.node_tree.nodes.get("Principled BSDF")
    bsdf.inputs["Base Color"].default_value = base_col
    bsdf.inputs["Metallic"].default_value = metallic
    bsdf.inputs["Roughness"].default_value = roughness
    return mat


def setup_world_and_render():
    scene = bpy.context.scene
    scene.render.engine = "BLENDER_EEVEE"
    scene.frame_start = 1
    scene.frame_end = TOTAL_FRAMES
    scene.render.fps = FPS
    scene.render.resolution_x = 1920
    scene.render.resolution_y = 1080
    scene.render.resolution_percentage = 100

    # Fast crisp EEVEE settings
    if hasattr(scene.eevee, "taa_render_samples"):
        scene.eevee.taa_render_samples = 24
    if hasattr(scene.eevee, "use_raytracing"):
        scene.eevee.use_raytracing = True

    # Output H.264 MP4 directly via Blender 5.2 media_type='VIDEO'
    img_set = scene.render.image_settings
    if hasattr(img_set, "media_type"):
        img_set.media_type = "VIDEO"
    else:
        img_set.file_format = "FFMPEG"
    scene.render.ffmpeg.format = "MPEG4"
    scene.render.ffmpeg.codec = "H264"
    scene.render.ffmpeg.constant_rate_factor = "HIGH"
    scene.render.ffmpeg.ffmpeg_preset = "GOOD"
    scene.render.filepath = OUT_MP4

    # Deep forest obsidian world
    world = bpy.data.worlds.new("SporeWorld")
    scene.world = world
    world.use_nodes = True
    nt = world.node_tree
    bg = nt.nodes.get("Background")
    if bg:
        bg.inputs["Color"].default_value = (0.004, 0.012, 0.009, 1.0)
        bg.inputs["Strength"].default_value = 0.85

    # Blender 5.2 native Compositor Bloom for real bioluminescent cinema glow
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
            glare.inputs["Threshold"].default_value = 1.6
        if "Strength" in glare.inputs:
            glare.inputs["Strength"].default_value = 0.28
        if "Size" in glare.inputs:
            glare.inputs["Size"].default_value = 0.72
        out_n = ng.nodes.new("NodeGroupOutput")
        ng.links.new(rl.outputs["Image"], glare.inputs["Image"])
        ng.links.new(glare.outputs["Image"], out_n.inputs["Image"])
        scene.compositing_node_group = ng
    except Exception as exc:
        print(f"[warn] compositor glare skipped: {exc}")


def build_floor_and_lights():
    # Reflective obsidian floor plane
    bpy.ops.mesh.primitive_plane_add(size=40.0, location=(0.0, 2.0, -1.78))
    floor = bpy.context.active_object
    floor.name = "ObsidianFloor"
    floor.data.materials.append(make_obsidian_mat("ObsidianFloorMat", (0.005, 0.015, 0.011, 1.0), 0.72, 0.15))

    # Ultra-subtle emerald rim mist far behind the mesh (no harsh horizon line)
    bpy.ops.mesh.primitive_plane_add(size=24.0, location=(0.0, 15.0, -1.77))
    hz = bpy.context.active_object
    hz.scale = (1.6, 0.015, 1.0)
    hz.data.materials.append(make_emission_mat("HorizonGlow", (0.02, 0.30, 0.18, 1.0), 0.22))

    # Key emerald area light
    bpy.ops.object.light_add(type="AREA", location=(-3.2, -2.5, 3.0))
    l1 = bpy.context.active_object
    l1.data.energy = 140.0
    l1.data.color = (0.35, 1.0, 0.72)
    l1.data.size = 4.0
    l1.rotation_euler = Euler((math.radians(52), 0, math.radians(-35)), "XYZ")

    # Cyan rim light from behind right
    bpy.ops.object.light_add(type="AREA", location=(3.6, 2.2, 2.4))
    l2 = bpy.context.active_object
    l2.data.energy = 120.0
    l2.data.color = (0.25, 0.92, 1.0)
    l2.data.size = 3.5
    l2.rotation_euler = Euler((math.radians(60), 0, math.radians(140)), "XYZ")

    # Soft lavender low accent light
    bpy.ops.object.light_add(type="POINT", location=(-2.5, 1.2, -0.9))
    l3 = bpy.context.active_object
    l3.data.energy = 45.0
    l3.data.color = (0.68, 0.48, 1.0)


def build_p2p_mycelial_mesh():
    rng = random.Random(42)
    node_positions = []
    # Wide sweeping 3D amphitheater arc of 18 peer nodes framing center-stage cleanly
    for i in range(18):
        angle = math.radians(-82 + i * (164 / 17.0))
        radius = rng.uniform(3.8, 6.4)
        x = math.sin(angle) * radius * 1.25
        y = math.cos(angle) * radius * 0.85 + 1.8
        z = rng.uniform(-1.25, 2.55)
        # Keep the central headline zone open so hero typography breathes cleanly
        if abs(x) < 2.2 and -0.45 < z < 1.25:
            z = 1.65 + rng.uniform(0.0, 0.75) if (i % 2 == 0) else -1.15 + rng.uniform(-0.2, 0.35)
        node_positions.append(Vector((x, y, z)))

    mat_node_mint = make_emission_mat("PeerNodeMint", COL_MINT, 4.5)
    mat_node_glow = make_emission_mat("PeerNodeGlow", COL_GLOW, 4.8)
    mat_node_lav = make_emission_mat("PeerNodeLav", COL_LAV, 4.2)
    node_mats = [mat_node_mint, mat_node_glow, mat_node_lav]

    mat_link = make_emission_mat("MeshFiber", (0.04, 0.55, 0.36, 1.0), 1.35)
    mat_pkt_cyan = make_emission_mat("PacketCyan", COL_GLOW, 7.5)
    mat_pkt_mint = make_emission_mat("PacketMint", COL_MINT, 7.0)

    # Create smooth glowing peer node spheres with gentle breathing hover
    for idx, pos in enumerate(node_positions):
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=3, radius=rng.uniform(0.055, 0.095), location=pos)
        obj = bpy.context.active_object
        bpy.ops.object.shade_smooth()
        obj.name = f"PeerNode_{idx:02d}"
        obj.data.materials.append(node_mats[idx % len(node_mats)])
        amp = rng.uniform(0.08, 0.20)
        phase = rng.uniform(0, math.tau)
        for f in range(1, TOTAL_FRAMES + 1, 60):
            dz = math.sin((f / TOTAL_FRAMES) * math.tau * 2.0 + phase) * amp
            obj.location = (pos.x, pos.y, pos.z + dz)
            obj.keyframe_insert(data_path="location", frame=f)
        set_bezier(obj)

    # Connect nearby peer nodes with luminous mycelial curves + animated data packets
    edges = []
    for i in range(len(node_positions)):
        dists = []
        for j in range(i + 1, len(node_positions)):
            d = (node_positions[i] - node_positions[j]).length
            if d < 3.4:
                dists.append((d, j))
        dists.sort()
        for _, j in dists[:2]:
            edges.append((node_positions[i], node_positions[j]))

    for eidx, (p0, p1) in enumerate(edges):
        mid = (p0 + p1) * 0.5 + Vector((0, 0.25, rng.uniform(-0.35, 0.35)))
        curve_data = bpy.data.curves.new(f"MeshEdge_{eidx:02d}", type="CURVE")
        curve_data.dimensions = "3D"
        curve_data.bevel_depth = 0.008
        curve_data.bevel_resolution = 2
        spline = curve_data.splines.new("BEZIER")
        spline.bezier_points.add(2)
        pts = [p0, mid, p1]
        for k, pt in enumerate(pts):
            bp = spline.bezier_points[k]
            bp.co = pt
            bp.handle_left_type = "AUTO"
            bp.handle_right_type = "AUTO"
        curve_obj = bpy.data.objects.new(f"MeshEdge_{eidx:02d}", curve_data)
        bpy.context.collection.objects.link(curve_obj)
        curve_obj.data.materials.append(mat_link)

        # Animated glowing data packet racing smoothly along this P2P edge
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=2, radius=0.032, location=p0)
        pkt = bpy.context.active_object
        bpy.ops.object.shade_smooth()
        pkt.name = f"Packet_{eidx:02d}"
        pkt.data.materials.append(mat_pkt_cyan if eidx % 2 == 0 else mat_pkt_mint)

        period = rng.randint(65, 110)
        offset = rng.randint(0, period)
        for f in range(1, TOTAL_FRAMES + 1, 10):
            t = ((f + offset) % period) / float(period)
            # Quadratic Bezier point along (p0, mid, p1)
            inv = 1.0 - t
            loc = (inv * inv) * p0 + (2 * inv * t) * mid + (t * t) * p1
            pkt.location = loc
            pkt.keyframe_insert(data_path="location", frame=f)


def build_floating_spores():
    rng = random.Random(1337)
    mats = [
        make_emission_mat("SporeMint", COL_MINT, 5.5),
        make_emission_mat("SporeGlow", COL_GLOW, 6.0),
        make_emission_mat("SporeLav", COL_LAV, 5.0),
        make_emission_mat("SporeAmber", COL_AMBER, 5.2),
    ]

    for i in range(135):
        x = rng.uniform(-6.5, 6.5)
        y = rng.uniform(-4.5, 7.5)
        z = rng.uniform(-1.6, 3.2)
        # Keep a clean viewing corridor directly in front of the terminal face
        if abs(x) < 2.1 and -2.8 < y < 0.3 and -1.0 < z < 1.3:
            x = (2.4 if x >= 0 else -2.4) + rng.uniform(-0.3, 0.3)

        r = rng.uniform(0.012, 0.034)
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=2, radius=r, location=(x, y, z))
        sp = bpy.context.active_object
        bpy.ops.object.shade_smooth()
        sp.name = f"Spore_{i:03d}"
        sp.data.materials.append(mats[i % len(mats)])

        rise = rng.uniform(0.45, 1.35)
        sway_x = rng.uniform(0.12, 0.42)
        phase = rng.uniform(0, math.tau)

        for f in (1, 150, 300, 450, 600):
            frac = (f - 1) / float(TOTAL_FRAMES - 1)
            nx = x + math.sin(frac * math.tau * 1.5 + phase) * sway_x
            nz = z + frac * rise
            sp.location = (nx, y, nz)
            sp.keyframe_insert(data_path="location", frame=f)
        set_bezier(sp)


def build_terminal_rig():
    # Parent empty for silky 3D motion of the entire floating glass terminal
    root = bpy.data.objects.new("TerminalRig", None)
    bpy.context.collection.objects.link(root)

    term_w = 3.92
    term_h = 2.286

    # 1. Dark beveled obsidian chassis behind the screen
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0, 0.055, 0))
    chassis = bpy.context.active_object
    chassis.name = "TerminalChassis"
    chassis.scale = (term_w + 0.14, 0.075, term_h + 0.14)
    bpy.ops.object.transform_apply(scale=True)
    bev = chassis.modifiers.new("Bevel", "BEVEL")
    bev.width = 0.035
    bev.segments = 4
    chassis.data.materials.append(make_obsidian_mat("ChassisMat", (0.006, 0.014, 0.011, 1.0), 0.85, 0.22))
    chassis.parent = root

    # 2. Bioluminescent emerald rim glow frame around the bezel
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0, 0.068, 0))
    rim = bpy.context.active_object
    rim.name = "TerminalRimGlow"
    rim.scale = (term_w + 0.165, 0.03, term_h + 0.165)
    bpy.ops.object.transform_apply(scale=True)
    rim_bev = rim.modifiers.new("Bevel", "BEVEL")
    rim_bev.width = 0.03
    rim_bev.segments = 3
    rim.data.materials.append(make_emission_mat("RimGlowMat", COL_MINT, 3.2))
    rim.parent = root

    # 3. Crisp 2K animated real Spore TUI screen plane facing -Y (towards camera)
    bpy.ops.mesh.primitive_plane_add(size=1.0, location=(0, 0.012, 0), rotation=(math.radians(90), 0, 0))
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
    bsdf = nt.nodes.new("ShaderNodeBsdfPrincipled")
    bsdf.inputs["Base Color"].default_value = (0.0, 0.0, 0.0, 1.0)
    bsdf.inputs["Roughness"].default_value = 0.12
    if "Specular IOR Level" in bsdf.inputs:
        bsdf.inputs["Specular IOR Level"].default_value = 0.25
    if "Emission Strength" in bsdf.inputs:
        bsdf.inputs["Emission Strength"].default_value = 1.02

    tex = nt.nodes.new("ShaderNodeTexImage")
    tex.image = img
    tex.image_user.frame_duration = TOTAL_FRAMES
    tex.image_user.frame_start = 1
    tex.image_user.frame_offset = 0
    tex.image_user.use_auto_refresh = True
    tex.extension = "CLIP"

    nt.links.new(tex.outputs["Color"], bsdf.inputs["Emission Color"])
    nt.links.new(bsdf.outputs["BSDF"], out.inputs["Surface"])
    screen.data.materials.append(mat)

    # Animate TerminalRig entrance, subtle living hover, and graceful finale exit
    kf_pos = [
        (1,   (0.0, 2.5, -5.0),  (math.radians(24), 0.0, math.radians(-12))),
        (94,  (0.0, 2.2, -4.8),  (math.radians(20), 0.0, math.radians(-10))),
        (124, (0.0, 0.0, 0.08),  (math.radians(0.6), 0.0, math.radians(3.2))),
        (235, (0.0, 0.0, 0.12),  (math.radians(-0.4), 0.0, math.radians(-2.8))),
        (315, (0.0, 0.0, 0.09),  (math.radians(0.2), 0.0, math.radians(1.6))),
        (395, (0.0, 0.0, 0.13),  (math.radians(0.5), 0.0, math.radians(-2.4))),
        (500, (0.0, 0.0, 0.10),  (math.radians(0.0), 0.0, math.radians(2.0))),
        (534, (0.0, 2.6, -4.8),  (math.radians(-20), 0.0, math.radians(10))),
        (600, (0.0, 3.0, -5.0),  (math.radians(-22), 0.0, math.radians(12))),
    ]
    for f, loc, rot in kf_pos:
        root.location = loc
        root.rotation_euler = Euler(rot, "XYZ")
        root.keyframe_insert(data_path="location", frame=f)
        root.keyframe_insert(data_path="rotation_euler", frame=f)
    set_bezier(root)
    return root


def add_hud_plane(name, png_path, cam, fade_keys):
    """Creates a camera-locked 16:9 transparent RGBA HUD overlay plane strictly in front of 3D scene."""
    # Place directly in camera-local space at z = -d (0.55m in front of lens, well ahead of all 3D geometry!)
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
    em.inputs["Strength"].default_value = 1.15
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
    nt.links.new(em.outputs["Emission"], mix.inputs[2])
    nt.links.new(mix.outputs["Shader"], out.inputs["Surface"])

    plane.data.materials.append(mat)

    for f, val in fade_keys:
        mult.inputs[1].default_value = val
        mult.inputs[1].keyframe_insert(data_path="default_value", frame=f)

    # Smooth opacity curves
    if nt.animation_data and nt.animation_data.action:
        act = nt.animation_data.action
        fcurves = []
        if hasattr(act, "fcurves") and act.fcurves:
            fcurves = list(act.fcurves)
        elif hasattr(act, "layers"):
            for layer in act.layers:
                for strip in layer.strips:
                    for bag in strip.channelbags:
                        fcurves.extend(bag.fcurves)
        for fc in fcurves:
            for kp in fc.keyframe_points:
                kp.interpolation = "BEZIER"
                kp.handle_left_type = "AUTO_CLAMPED"
                kp.handle_right_type = "AUTO_CLAMPED"

    return plane


def build_camera_and_huds():
    bpy.ops.object.camera_add(location=(0.0, -7.2, 0.4))
    cam = bpy.context.active_object
    cam.name = "MainCamera"
    cam.data.lens = 50.0
    cam.data.sensor_width = 36.0
    cam.data.clip_start = 0.05
    cam.data.clip_end = 100.0
    bpy.context.scene.camera = cam

    # Target empty so camera always tracks smoothly toward center-stage
    target = bpy.data.objects.new("CamTarget", None)
    target.location = (0.0, 0.0, 0.14)
    bpy.context.collection.objects.link(target)

    track = cam.constraints.new(type="TRACK_TO")
    track.target = target
    track.track_axis = "TRACK_NEGATIVE_Z"
    track.up_axis = "UP_Y"

    # Keep terminal text and HUD typography 100% tack-sharp (bloom provides cinema depth)
    cam.data.dof.use_dof = False

    # Smooth 20-second cinematic camera choreography:
    # At dist ~8.0m with 50mm lens, the beveled 3.92x2.29m terminal fills ~75% height cleanly
    # between the top pill badge and bottom caption with zero overlap!
    cam_keys = [
        (1,   (0.00, -10.20, 0.65)),
        (94,  (-0.65, -8.90, 0.38)),
        (124, (-0.55, -8.15, 0.18)),
        (235, (0.55,  -8.05, 0.16)),
        (260, (0.25,  -7.85, 0.12)),
        (390, (-0.28, -7.85, 0.14)),
        (415, (0.48,  -7.95, 0.18)),
        (500, (-0.42, -8.15, 0.18)),
        (536, (0.00,  -9.30, 0.48)),
        (600, (0.00, -10.10, 0.62)),
    ]
    for f, loc in cam_keys:
        cam.location = loc
        cam.keyframe_insert(data_path="location", frame=f)
    set_bezier(cam)

    # Camera-locked crisp 2K transparent HUD plates
    add_hud_plane("HUD_Hook", os.path.join(HUD_DIR, "hud_hook.png"), cam, [
        (1, 0.0), (10, 0.0), (26, 1.0), (86, 1.0), (104, 0.0),
    ])
    add_hud_plane("HUD_Badge_TUI", os.path.join(HUD_DIR, "hud_badge_tui.png"), cam, [
        (1, 0.0), (114, 0.0), (130, 1.0), (228, 1.0), (240, 0.0),
    ])
    add_hud_plane("HUD_Badge_Pull", os.path.join(HUD_DIR, "hud_badge_pull.png"), cam, [
        (1, 0.0), (244, 0.0), (258, 1.0), (378, 1.0), (390, 0.0),
    ])
    add_hud_plane("HUD_Badge_Share", os.path.join(HUD_DIR, "hud_badge_share.png"), cam, [
        (1, 0.0), (394, 0.0), (408, 1.0), (492, 1.0), (506, 0.0),
    ])
    add_hud_plane("HUD_Finale", os.path.join(HUD_DIR, "hud_finale.png"), cam, [
        (1, 0.0), (512, 0.0), (534, 1.0), (600, 1.0),
    ])


def main():
    clear_scene()
    setup_world_and_render()
    build_floor_and_lights()
    build_p2p_mycelial_mesh()
    build_floating_spores()
    build_terminal_rig()
    build_camera_and_huds()

    bpy.ops.wm.save_as_mainfile(filepath=OUT_BLEND)
    print(f"[spore-video] Saved Blender project -> {OUT_BLEND}")

    # Render preview PNGs of key scenes first if SPORE_PREVIEW_ONLY=1, else render full 600-frame MP4!
    if os.environ.get("SPORE_PREVIEW_ONLY") == "1":
        scene = bpy.context.scene
        if hasattr(scene.render.image_settings, "media_type"):
            scene.render.image_settings.media_type = "IMAGE"
        scene.render.image_settings.file_format = "PNG"
        for f in (50, 160, 300, 370, 455, 560):
            scene.frame_set(f)
            scene.render.filepath = os.path.join(MEDIA_DIR, f"preview_{f:04d}.png")
            bpy.ops.render.render(write_still=True)
        print("[spore-video] Rendered preview keyframes!")
        return

    print(f"[spore-video] Rendering 600 frames (20s @ 30fps) -> {OUT_MP4} ...")
    bpy.ops.render.render(animation=True)
    print(f"[spore-video] COMPLETE -> {OUT_MP4}")


if __name__ == "__main__":
    main()
