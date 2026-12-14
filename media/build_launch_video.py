"""
Blender 5.2 LTS Python script to build and render the 45-second Spore launch film
(1920x1080, 30fps, 1350 frames, H.264 MP4) featuring:
  - True 3D sculpted beveled-voxel Spore Mascot seeding luminous mini-spores to
    awaken 8 orbital peer mascots while receiving bi-directional P2P seeds back
  - Clean minimalist obsidian mirror stage with concentric bioluminescent ripples
  - Crisp floating beveled glass terminal running real Spore TUI & CLI sequences
  - Blender 5.2 native High-Quality Bloom compositor

Run preview keyframes (~35s):
  $env:SPORE_PREVIEW_ONLY="1"; blender --background --python build_launch_video.py

Run full 45s 1080p MP4 render (~7 min on RX 7800 XT):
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
FLOOR_Z = -1.78

# Bioluminescent Spore palette (linear-friendly RGB)
COL_MINT = (0.04, 0.85, 0.42, 1.0)
COL_EMERALD = (0.02, 0.56, 0.28, 1.0)
COL_GLOW = (0.06, 0.92, 1.00, 1.0)
COL_LAV = (0.50, 0.30, 1.00, 1.0)
COL_AMBER = (1.00, 0.65, 0.14, 1.0)
COL_CREAM = (0.92, 0.88, 0.76, 1.0)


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


def make_principled_mat(
    name,
    base_col,
    metallic=0.0,
    roughness=0.28,
    emission_col=None,
    emission_strength=0.0,
    coat=0.25,
):
    mat = bpy.data.materials.new(name=name)
    mat.use_nodes = True
    bsdf = mat.node_tree.nodes.get("Principled BSDF")
    bsdf.inputs["Base Color"].default_value = base_col
    bsdf.inputs["Metallic"].default_value = metallic
    bsdf.inputs["Roughness"].default_value = roughness
    if "Coat Weight" in bsdf.inputs:
        bsdf.inputs["Coat Weight"].default_value = coat
    if emission_col is not None and "Emission Color" in bsdf.inputs:
        bsdf.inputs["Emission Color"].default_value = emission_col
        bsdf.inputs["Emission Strength"].default_value = emission_strength
    return mat


def add_bevel_box(name, size_xyz, loc_xyz, mat, parent, bevel_w=0.05, segments=3):
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0.0, 0.0, 0.0))
    obj = bpy.context.active_object
    obj.name = name
    obj.scale = size_xyz
    bpy.ops.object.transform_apply(scale=True)
    bev = obj.modifiers.new("Bevel", "BEVEL")
    bev.width = bevel_w
    bev.segments = segments
    bpy.ops.object.shade_smooth()
    obj.data.materials.append(mat)
    obj.parent = parent
    obj.location = loc_xyz
    return obj


def setup_world_and_render():
    scene = bpy.context.scene
    scene.render.engine = "BLENDER_EEVEE"
    scene.frame_start = 1
    scene.frame_end = TOTAL_FRAMES
    scene.render.fps = FPS
    scene.render.resolution_x = 1920
    scene.render.resolution_y = 1080
    scene.render.resolution_percentage = 100

    if hasattr(scene.eevee, "taa_render_samples"):
        scene.eevee.taa_render_samples = 24
    if hasattr(scene.eevee, "use_raytracing"):
        scene.eevee.use_raytracing = True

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

    # Deep rich bioluminescent forest night world
    world = bpy.data.worlds.new("SporeWorld")
    scene.world = world
    world.use_nodes = True
    bg = world.node_tree.nodes.get("Background")
    if bg:
        bg.inputs["Color"].default_value = (0.003, 0.011, 0.008, 1.0)
        bg.inputs["Strength"].default_value = 0.85

    # Blender 5.2 native High-Quality Bloom compositor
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
            glare.inputs["Threshold"].default_value = 1.45
        if "Strength" in glare.inputs:
            glare.inputs["Strength"].default_value = 0.30
        if "Size" in glare.inputs:
            glare.inputs["Size"].default_value = 0.72
        out_n = ng.nodes.new("NodeGroupOutput")
        ng.links.new(rl.outputs["Image"], glare.inputs["Image"])
        ng.links.new(glare.outputs["Image"], out_n.inputs["Image"])
        scene.compositing_node_group = ng
    except Exception as exc:
        print(f"[warn] compositor bloom skipped: {exc}")


def build_stage_and_lights():
    # Sleek reflective obsidian glass floor
    bpy.ops.mesh.primitive_plane_add(size=48.0, location=(0.0, 2.0, FLOOR_Z))
    floor = bpy.context.active_object
    floor.name = "ObsidianFloor"
    floor.data.materials.append(
        make_principled_mat("ObsidianFloorMat", (0.004, 0.013, 0.009, 1.0), metallic=0.78, roughness=0.13, coat=0.4)
    )

    # Hero obsidian glass pedestal disc at center stage
    bpy.ops.mesh.primitive_cylinder_add(vertices=64, radius=1.18, depth=0.07, location=(0.0, 0.65, FLOOR_Z + 0.035))
    ped = bpy.context.active_object
    ped.name = "HeroPedestal"
    bpy.ops.object.shade_smooth()
    ped.data.materials.append(
        make_principled_mat("HeroPedestalMat", (0.008, 0.022, 0.016, 1.0), metallic=0.88, roughness=0.14, coat=0.6)
    )

    # Clean minimalist concentric luminous ripple rings on the obsidian floor (NO ugly wireframe!)
    ring_specs = [
        (1.22, 0.016, COL_MINT, 2.6),
        (2.45, 0.011, COL_EMERALD, 1.5),
        (3.90, 0.009, COL_GLOW, 0.95),
        (5.50, 0.008, COL_EMERALD, 0.65),
    ]
    for idx, (rad, thick, col, strength) in enumerate(ring_specs):
        bpy.ops.mesh.primitive_torus_add(
            major_segments=96,
            minor_segments=12,
            major_radius=rad,
            minor_radius=thick,
            location=(0.0, 0.65, FLOOR_Z + 0.018),
        )
        ring = bpy.context.active_object
        ring.name = f"RippleRing_{idx}"
        bpy.ops.object.shade_smooth()
        mat = make_emission_mat(f"RippleRingMat_{idx}", col, strength)
        ring.data.materials.append(mat)
        # Gentle organic breathing pulse
        for f in range(1, TOTAL_FRAMES + 1, 90):
            s = 1.0 + 0.025 * math.sin((f / 90.0) * math.pi + idx * 0.9)
            ring.scale = (s, s, 1.0)
            ring.keyframe_insert(data_path="scale", frame=f)
        set_bezier(ring)

    # Studio 3-point bioluminescent lighting for tactile 3D designer-toy shading
    bpy.ops.object.light_add(type="AREA", location=(-3.6, -3.4, 3.6))
    key = bpy.context.active_object
    key.data.energy = 210.0
    key.data.color = (0.45, 1.0, 0.78)
    key.data.size = 4.2
    key.rotation_euler = Euler((math.radians(52), 0, math.radians(-38)), "XYZ")

    bpy.ops.object.light_add(type="AREA", location=(3.8, -2.0, 2.8))
    fill = bpy.context.active_object
    fill.data.energy = 155.0
    fill.data.color = (0.72, 0.94, 1.0)
    fill.data.size = 4.0
    fill.rotation_euler = Euler((math.radians(58), 0, math.radians(48)), "XYZ")

    # Warm front-low soft bounce so the hero mascot's cream face reads warm & inviting
    bpy.ops.object.light_add(type="AREA", location=(0.0, -3.5, 0.4))
    front = bpy.context.active_object
    front.data.energy = 68.0
    front.data.color = (1.0, 0.96, 0.88)
    front.data.size = 3.2
    front.rotation_euler = Euler((math.radians(82), 0, 0), "XYZ")

    # Lavender rim backlight for dimensional depth
    bpy.ops.object.light_add(type="AREA", location=(0.0, 5.8, 3.2))
    rim = bpy.context.active_object
    rim.data.energy = 190.0
    rim.data.color = (0.62, 0.42, 1.0)
    rim.data.size = 5.5
    rim.rotation_euler = Euler((math.radians(-128), 0, 0), "XYZ")


def create_spore_mascot(name, location, scale=1.0, start_awake=True, wake_frame=None, accent_col=COL_MINT):
    """
    Sculpts our faithful 3D beveled-voxel Spore Mushroom Mascot figurine!
    If start_awake=False and wake_frame is set, the mascot visibly wakes up
    (glow turns on + joyful bounce) the exact frame a seed lands on it!
    """
    root = bpy.data.objects.new(name, None)
    bpy.context.collection.objects.link(root)
    root.location = location
    root.scale = (scale, scale, scale)

    # Materials (unique per mascot if it animates wake-up emission!)
    init_cap_em = 0.85 if start_awake else 0.03
    init_eye_em = 5.2 if start_awake else 0.06
    init_spot_em = 2.0 if start_awake else 0.05

    mat_cap_top = make_principled_mat(
        f"{name}_CapTop",
        accent_col if start_awake else (0.04, 0.14, 0.10, 1.0),
        metallic=0.08,
        roughness=0.22,
        emission_col=accent_col,
        emission_strength=init_cap_em,
        coat=0.75,
    )
    mat_cap_brim = make_principled_mat(
        f"{name}_CapBrim",
        COL_EMERALD if start_awake else (0.02, 0.09, 0.07, 1.0),
        metallic=0.10,
        roughness=0.26,
        emission_col=accent_col,
        emission_strength=init_cap_em * 0.6,
        coat=0.6,
    )
    mat_spots = make_principled_mat(
        f"{name}_Spots",
        COL_CREAM,
        metallic=0.0,
        roughness=0.18,
        emission_col=COL_CREAM,
        emission_strength=init_spot_em,
        coat=0.5,
    )
    mat_body = make_principled_mat(
        f"{name}_Body",
        (0.92, 0.89, 0.78, 1.0),
        metallic=0.0,
        roughness=0.28,
        emission_col=COL_CREAM,
        emission_strength=0.12 if start_awake else 0.01,
        coat=0.35,
    )
    mat_visor = make_principled_mat(
        f"{name}_Visor",
        (0.012, 0.026, 0.022, 1.0),
        metallic=0.45,
        roughness=0.12,
        coat=0.8,
    )
    mat_feet = make_principled_mat(
        f"{name}_Feet",
        (0.18, 0.22, 0.20, 1.0),
        metallic=0.25,
        roughness=0.35,
    )
    mat_eyes = make_emission_mat(f"{name}_Eyes", COL_GLOW, init_eye_em)
    mat_gill = make_emission_mat(f"{name}_Gill", accent_col, 2.2 if start_awake else 0.05)

    # 1. Two cute little rounded feet
    add_bevel_box(f"{name}_FootL", (0.18, 0.24, 0.16), (-0.19, 0.0, 0.08), mat_feet, root, 0.045)
    add_bevel_box(f"{name}_FootR", (0.18, 0.24, 0.16), (0.19, 0.0, 0.08), mat_feet, root, 0.045)

    # 2. Warm ceramic stem & head block
    add_bevel_box(f"{name}_Stem", (0.62, 0.50, 0.25), (0.0, 0.0, 0.27), mat_body, root, 0.06)
    add_bevel_box(f"{name}_Head", (0.76, 0.56, 0.34), (0.0, 0.0, 0.54), mat_body, root, 0.065)

    # 3. Sleek dark face visor recess + two glowing cyan eyes facing -Y
    add_bevel_box(f"{name}_Visor", (0.48, 0.07, 0.22), (0.0, -0.265, 0.55), mat_visor, root, 0.028)
    for side, ex in (("L", -0.115), ("R", 0.115)):
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=3, radius=0.054, location=(0.0, 0.0, 0.0))
        eye = bpy.context.active_object
        eye.name = f"{name}_Eye{side}"
        bpy.ops.object.shade_smooth()
        eye.data.materials.append(mat_eyes)
        eye.parent = root
        eye.location = (ex, -0.305, 0.555)

    # 4. Luminous bioluminescent gill ring underneath cap
    bpy.ops.mesh.primitive_cylinder_add(vertices=32, radius=0.52, depth=0.05, location=(0.0, 0.0, 0.0))
    gill = bpy.context.active_object
    gill.name = f"{name}_Gill"
    bpy.ops.object.shade_smooth()
    gill.data.materials.append(mat_gill)
    gill.parent = root
    gill.location = (0.0, 0.0, 0.72)

    # 5. Three-tier beveled voxel mushroom cap (exact silhouette of TUI mascot!)
    add_bevel_box(f"{name}_CapBrim", (1.30, 0.98, 0.17), (0.0, 0.0, 0.80), mat_cap_brim, root, 0.055)
    add_bevel_box(f"{name}_CapMid", (1.14, 0.88, 0.21), (0.0, 0.0, 0.97), mat_cap_top, root, 0.065)
    add_bevel_box(f"{name}_CapCrown", (0.78, 0.66, 0.18), (0.0, 0.0, 1.14), mat_cap_top, root, 0.065)

    # 6. Iconic glowing cream cap spots (front pair + side/back spots)
    spot_coords = [
        (-0.27, -0.41, 0.98),
        (0.27, -0.41, 0.98),
        (-0.48, 0.08, 0.97),
        (0.48, 0.08, 0.97),
        (0.0, 0.41, 1.00),
    ]
    for sidx, sc in enumerate(spot_coords):
        add_bevel_box(f"{name}_Spot{sidx}", (0.16, 0.12, 0.13), sc, mat_spots, root, 0.038, 2)

    # Animate wake-up glow transition when a seed arrives!
    if (not start_awake) and (wake_frame is not None):
        f0 = max(1, wake_frame - 2)
        f1 = wake_frame + 10

        def anim_bsdf_wake(mat, col_off, col_on, em_off, em_on):
            bsdf = mat.node_tree.nodes.get("Principled BSDF")
            bsdf.inputs["Base Color"].default_value = col_off
            bsdf.inputs["Base Color"].keyframe_insert("default_value", frame=f0)
            bsdf.inputs["Base Color"].default_value = col_on
            bsdf.inputs["Base Color"].keyframe_insert("default_value", frame=f1)
            bsdf.inputs["Emission Strength"].default_value = em_off
            bsdf.inputs["Emission Strength"].keyframe_insert("default_value", frame=f0)
            bsdf.inputs["Emission Strength"].default_value = em_on
            bsdf.inputs["Emission Strength"].keyframe_insert("default_value", frame=f1)

        anim_bsdf_wake(mat_cap_top, (0.04, 0.14, 0.10, 1.0), accent_col, 0.03, 0.95)
        anim_bsdf_wake(mat_cap_brim, (0.02, 0.09, 0.07, 1.0), COL_EMERALD, 0.02, 0.55)
        anim_bsdf_wake(mat_spots, (0.28, 0.28, 0.25, 1.0), COL_CREAM, 0.04, 2.2)

        for em_mat, target_s in ((mat_eyes, 5.5), (mat_gill, 2.2)):
            em_node = next(n for n in em_mat.node_tree.nodes if n.type == "EMISSION")
            em_node.inputs["Strength"].default_value = 0.05
            em_node.inputs["Strength"].keyframe_insert("default_value", frame=f0)
            em_node.inputs["Strength"].default_value = target_s
            em_node.inputs["Strength"].keyframe_insert("default_value", frame=f1)

    return root


def spawn_seed_arc(name, start_pos, end_pos, f_start, f_end, arc_height, color, is_mini_spore=True):
    """
    Launches a luminous glowing miniature Spore-Seed (with 4 trailing glowing comet droplets!)
    along a silky 3D parabolic arc from start_pos to end_pos, plus an impact ripple on arrival!
    """
    mat_core = make_emission_mat(f"{name}_CoreMat", color, 8.5)
    mat_cap = make_emission_mat(f"{name}_CapMat", color, 5.2)

    # Miniature spore seed: glowing orb core + cute tiny luminous mushroom cap halo!
    seed_root = bpy.data.objects.new(name, None)
    bpy.context.collection.objects.link(seed_root)

    bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=2, radius=0.068, location=(0, 0, 0))
    core = bpy.context.active_object
    core.name = f"{name}_Core"
    bpy.ops.object.shade_smooth()
    core.data.materials.append(mat_core)
    core.parent = seed_root

    if is_mini_spore:
        # Tiny adorable glowing mini mushroom cap riding on the launched seed!
        bpy.ops.mesh.primitive_uv_sphere_add(segments=16, ring_count=10, radius=0.105, location=(0, 0, 0))
        mcap = bpy.context.active_object
        mcap.name = f"{name}_MiniCap"
        mcap.scale = (1.15, 1.15, 0.58)
        bpy.ops.object.transform_apply(scale=True)
        bpy.ops.object.shade_smooth()
        mcap.data.materials.append(mat_cap)
        mcap.parent = seed_root
        mcap.location = (0.0, 0.0, 0.055)

    p0 = Vector(start_pos)
    p1 = Vector(end_pos)
    dur = max(6, f_end - f_start)

    def arc_point(t):
        pos = p0.lerp(p1, t)
        pos.z += arc_height * 4.0 * t * (1.0 - t)
        return pos

    # Hidden before launch and after landing via zero scale
    seed_root.scale = (0.001, 0.001, 0.001)
    seed_root.location = p0
    seed_root.keyframe_insert("scale", frame=max(1, f_start - 1))
    seed_root.keyframe_insert("location", frame=max(1, f_start - 1))

    steps = 12
    for s in range(steps + 1):
        t = s / float(steps)
        fr = int(round(f_start + t * dur))
        seed_root.location = arc_point(t)
        # Pop cleanly in on launch, shrink gracefully on absorption
        sc = 1.0
        if t < 0.12:
            sc = 0.25 + 0.75 * (t / 0.12)
        elif t > 0.88:
            sc = 1.0 - 0.75 * ((t - 0.88) / 0.12)
        seed_root.scale = (sc, sc, sc)
        seed_root.keyframe_insert("location", frame=fr)
        seed_root.keyframe_insert("scale", frame=fr)

    seed_root.scale = (0.001, 0.001, 0.001)
    seed_root.keyframe_insert("scale", frame=min(TOTAL_FRAMES, f_end + 1))

    # 3 luminous comet-tail droplets trailing smoothly behind the seed
    for tidx in range(1, 4):
        lag = tidx * 2
        tr = 0.044 * (1.0 - tidx * 0.22)
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=2, radius=tr, location=p0)
        drop = bpy.context.active_object
        drop.name = f"{name}_Trail{tidx}"
        bpy.ops.object.shade_smooth()
        drop.data.materials.append(make_emission_mat(f"{name}_TrMat{tidx}", color, 6.0 - tidx * 1.3))
        drop.scale = (0.001, 0.001, 0.001)
        drop.keyframe_insert("scale", frame=max(1, f_start + lag - 1))
        for s in range(steps + 1):
            t = s / float(steps)
            fr = int(round(f_start + lag + t * (dur - lag)))
            if fr > f_end:
                break
            drop.location = arc_point(max(0.0, t - tidx * 0.045))
            drop.scale = (1.0, 1.0, 1.0)
            drop.keyframe_insert("location", frame=fr)
            drop.keyframe_insert("scale", frame=fr)
        drop.scale = (0.001, 0.001, 0.001)
        drop.keyframe_insert("scale", frame=min(TOTAL_FRAMES, f_end + 1))


def build_mascot_swarm_world():
    # 1. HERO 3D SPORE MASCOT at center stage!
    hero_base = Vector((0.0, 0.65, FLOOR_Z + 0.07))
    hero = create_spore_mascot("HeroSporeMascot", hero_base, scale=1.22, start_awake=True, accent_col=COL_MINT)

    # Animate Hero Mascot: lively seeding hops in Act 1, glides cleanly below stage during Acts 2-5,
    # and rises triumphantly back up in Act 6 Finale!
    hero_keyframes = [
        # Act 1A: Joyful launching bounces as it seeds peer mascots
        (1,    (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(-8)),  (1.22, 1.22, 1.22)),
        (24,   (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(-14)), (1.28, 1.28, 1.12)),
        (34,   (0.0, 0.65, FLOOR_Z + 0.34), (0.0, 0.0, math.radians(-10)), (1.16, 1.16, 1.32)),
        (46,   (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(6)),   (1.25, 1.25, 1.17)),
        (68,   (0.0, 0.65, FLOOR_Z + 0.30), (0.0, 0.0, math.radians(14)),  (1.17, 1.17, 1.30)),
        (82,   (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(4)),   (1.24, 1.24, 1.19)),
        (106,  (0.0, 0.65, FLOOR_Z + 0.28), (0.0, 0.0, math.radians(-12)), (1.18, 1.18, 1.28)),
        (122,  (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(0)),   (1.22, 1.22, 1.22)),
        # Act 1B: Happy receiving pulses as peers seed back into Hero!
        (165,  (0.0, 0.65, FLOOR_Z + 0.22), (0.0, 0.0, math.radians(10)),  (1.26, 1.26, 1.26)),
        (195,  (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(-6)),  (1.22, 1.22, 1.20)),
        (230,  (0.0, 0.65, FLOOR_Z + 0.16), (0.0, 0.0, math.radians(4)),   (1.24, 1.24, 1.24)),
        (246,  (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, 0.0),               (1.22, 1.22, 1.22)),
        # Smoothly sink cleanly below obsidian floor during Acts 2-5 terminal showcase
        (274,  (0.0, 0.65, FLOOR_Z - 2.60), (0.0, 0.0, 0.0),               (0.01, 0.01, 0.01)),
        (1152, (0.0, 0.65, FLOOR_Z - 2.60), (0.0, 0.0, 0.0),               (0.01, 0.01, 0.01)),
        # Act 6 Finale: Triumphant rise back onto pedestal!
        (1188, (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(-6)),  (1.24, 1.24, 1.24)),
        (1235, (0.0, 0.65, FLOOR_Z + 0.24), (0.0, 0.0, math.radians(8)),   (1.20, 1.20, 1.28)),
        (1275, (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, math.radians(-4)),  (1.24, 1.24, 1.20)),
        (1315, (0.0, 0.65, FLOOR_Z + 0.18), (0.0, 0.0, math.radians(4)),   (1.22, 1.22, 1.25)),
        (1350, (0.0, 0.65, FLOOR_Z + 0.07), (0.0, 0.0, 0.0),               (1.22, 1.22, 1.22)),
    ]
    for f, loc, rot, sc in hero_keyframes:
        hero.location = loc
        hero.rotation_euler = Euler(rot, "XYZ")
        hero.scale = sc
        hero.keyframe_insert("location", frame=f)
        hero.keyframe_insert("rotation_euler", frame=f)
        hero.keyframe_insert("scale", frame=f)
    set_bezier(hero)

    # 2. EIGHT ORBITAL PEER SPORE MASCOTS (start dim/asleep, wake up glowing when seeded!)
    # Wide clean amphitheater layout so outer peers softly frame Acts 2-5 terminal left & right!
    peer_specs = [
        # (x, y, z_offset, face_yaw_deg, wake_frame, accent_col)
        (-4.05, 2.35, 0.10, -26, 62,  COL_MINT),
        (-2.95, 3.25, 0.28, -18, 76,  COL_GLOW),
        (-1.85, 3.95, 0.45, -11, 92,  COL_LAV),
        (-0.92, 4.55, 0.58, -5,  108, COL_MINT),
        (0.92,  4.55, 0.58, 5,   114, COL_GLOW),
        (1.85,  3.95, 0.45, 11,  98,  COL_MINT),
        (2.95,  3.25, 0.28, 18,  84,  COL_LAV),
        (4.05,  2.35, 0.10, 26,  68,  COL_GLOW),
    ]

    hero_cap_pos = Vector((0.0, 0.65, FLOOR_Z + 1.50))
    peer_cap_positions = []

    for idx, (px, py, pz_off, yaw_deg, wake_f, accent) in enumerate(peer_specs):
        base_z = FLOOR_Z + 0.12 + pz_off
        # Sleek floating dark obsidian disc beneath each peer mascot
        bpy.ops.mesh.primitive_cylinder_add(vertices=32, radius=0.46, depth=0.04, location=(px, py, base_z - 0.02))
        disc = bpy.context.active_object
        disc.name = f"PeerDisc_{idx}"
        bpy.ops.object.shade_smooth()
        disc.data.materials.append(
            make_principled_mat(f"PeerDiscMat_{idx}", (0.008, 0.020, 0.015, 1.0), metallic=0.85, roughness=0.15)
        )

        # Glowing ring around peer disc that turns on when awakened!
        bpy.ops.mesh.primitive_torus_add(
            major_segments=40, minor_segments=8, major_radius=0.47, minor_radius=0.012, location=(px, py, base_z - 0.01)
        )
        pring = bpy.context.active_object
        pring.name = f"PeerRing_{idx}"
        bpy.ops.object.shade_smooth()
        pring_mat = make_emission_mat(f"PeerRingMat_{idx}", accent, 0.08)
        pring.data.materials.append(pring_mat)
        em_n = next(n for n in pring_mat.node_tree.nodes if n.type == "EMISSION")
        em_n.inputs["Strength"].default_value = 0.08
        em_n.inputs["Strength"].keyframe_insert("default_value", frame=wake_f - 2)
        em_n.inputs["Strength"].default_value = 2.8
        em_n.inputs["Strength"].keyframe_insert("default_value", frame=wake_f + 10)

        peer = create_spore_mascot(
            f"PeerSpore_{idx:02d}",
            (px, py, base_z),
            scale=0.56,
            start_awake=False,
            wake_frame=wake_f,
            accent_col=accent,
        )
        peer.rotation_euler = Euler((0.0, 0.0, math.radians(yaw_deg)), "XYZ")

        # Gentle hover + happy wake-up hop right when the seed lands!
        peer.location = (px, py, base_z)
        peer.keyframe_insert("location", frame=1)
        peer.location = (px, py, base_z)
        peer.keyframe_insert("location", frame=wake_f - 1)
        peer.location = (px, py, base_z + 0.24)
        peer.keyframe_insert("location", frame=wake_f + 8)
        peer.location = (px, py, base_z)
        peer.keyframe_insert("location", frame=wake_f + 18)

        # Gentle living bob through rest of film
        for f in range(wake_f + 60, TOTAL_FRAMES + 1, 75):
            bob = 0.08 * math.sin((f / 75.0) * math.pi + idx * 1.1)
            peer.location = (px, py, base_z + bob)
            peer.keyframe_insert("location", frame=f)
        set_bezier(peer)

        p_cap = Vector((px, py, base_z + 0.72))
        peer_cap_positions.append((p_cap, accent, wake_f))

        # ACT 1A OUTBOUND: Hero launches glowing mini-spore copy to awaken this peer!
        launch_f = max(18, wake_f - 32)
        spawn_seed_arc(
            f"SeedOut_{idx:02d}",
            hero_cap_pos,
            p_cap,
            launch_f,
            wake_f,
            arc_height=0.85 + (idx % 3) * 0.22,
            color=COL_MINT if idx % 2 == 0 else COL_GLOW,
            is_mini_spore=True,
        )

    # ACT 1B INBOUND & PEER-TO-PEER: Awakened peers send glowing seeds BACK to Hero + across mesh!
    inbound_arcs = [
        (0, 118, 152, COL_GLOW),
        (7, 126, 160, COL_LAV),
        (1, 146, 182, COL_AMBER),
        (6, 154, 190, COL_GLOW),
        (2, 174, 208, COL_MINT),
        (5, 186, 222, COL_LAV),
        (3, 200, 234, COL_AMBER),
        (4, 210, 244, COL_GLOW),
    ]
    for aidx, (pidx, fs, fe, col) in enumerate(inbound_arcs):
        p_cap, _, _ = peer_cap_positions[pidx]
        spawn_seed_arc(f"SeedBack_{aidx:02d}", p_cap, hero_cap_pos, fs, fe, 0.95, col, is_mini_spore=True)

    # Peer-to-peer cross-seeding arcs during Act 1B (true P2P mesh!)
    p2p_pairs = [(0, 2, 138, 172, COL_MINT), (7, 5, 144, 178, COL_GLOW), (1, 4, 168, 204, COL_LAV), (6, 3, 180, 216, COL_AMBER)]
    for xidx, (i0, i1, fs, fe, col) in enumerate(p2p_pairs):
        spawn_seed_arc(f"SeedP2P_{xidx:02d}", peer_cap_positions[i0][0], peer_cap_positions[i1][0], fs, fe, 0.72, col, is_mini_spore=True)

    # ACT 6 FINALE: Thriving bi-directional celebratory seed streams beneath SPORE logo!
    finale_arcs = [
        (hero_cap_pos, peer_cap_positions[0][0], 1194, 1228, COL_MINT),
        (hero_cap_pos, peer_cap_positions[7][0], 1198, 1232, COL_GLOW),
        (peer_cap_positions[1][0], hero_cap_pos, 1212, 1246, COL_LAV),
        (peer_cap_positions[6][0], hero_cap_pos, 1218, 1252, COL_AMBER),
        (hero_cap_pos, peer_cap_positions[2][0], 1236, 1270, COL_MINT),
        (hero_cap_pos, peer_cap_positions[5][0], 1240, 1274, COL_GLOW),
        (peer_cap_positions[0][0], peer_cap_positions[3][0], 1252, 1288, COL_MINT),
        (peer_cap_positions[7][0], peer_cap_positions[4][0], 1256, 1292, COL_LAV),
        (peer_cap_positions[3][0], hero_cap_pos, 1274, 1308, COL_GLOW),
        (peer_cap_positions[4][0], hero_cap_pos, 1278, 1312, COL_AMBER),
        (hero_cap_pos, peer_cap_positions[1][0], 1296, 1332, COL_MINT),
        (hero_cap_pos, peer_cap_positions[6][0], 1300, 1336, COL_GLOW),
    ]
    for fidx, (sp, ep, fs, fe, col) in enumerate(finale_arcs):
        spawn_seed_arc(f"SeedFinale_{fidx:02d}", sp, ep, fs, fe, 0.88, col, is_mini_spore=True)


def build_floating_spores():
    rng = random.Random(2026)
    mats = [
        make_emission_mat("SporeMint", COL_MINT, 4.8),
        make_emission_mat("SporeGlow", COL_GLOW, 5.2),
        make_emission_mat("SporeLav", COL_LAV, 4.6),
        make_emission_mat("SporeAmber", COL_AMBER, 4.8),
    ]

    for i in range(95):
        x = rng.uniform(-6.8, 6.8)
        y = rng.uniform(1.1, 7.6)
        z = rng.uniform(-1.4, 3.1)
        # Keep sky behind centered hero headlines quiet and terminal corridor 100% clear
        if abs(x) < 2.6 and z > 0.9:
            x = (3.1 if x >= 0 else -3.1) + rng.uniform(-0.3, 0.3)

        r = rng.uniform(0.012, 0.032)
        bpy.ops.mesh.primitive_ico_sphere_add(subdivisions=2, radius=r, location=(x, y, z))
        sp = bpy.context.active_object
        bpy.ops.object.shade_smooth()
        sp.name = f"SporeMote_{i:03d}"
        sp.data.materials.append(mats[i % len(mats)])

        rise = rng.uniform(0.65, 1.80)
        sway_x = rng.uniform(0.14, 0.44)
        phase = rng.uniform(0, math.tau)

        for f in (1, 338, 675, 1012, TOTAL_FRAMES):
            frac = (f - 1) / float(TOTAL_FRAMES - 1)
            nx = x + math.sin(frac * math.tau * 2.0 + phase) * sway_x
            nz = z + frac * rise
            sp.location = (nx, y, nz)
            sp.keyframe_insert(data_path="location", frame=f)
        set_bezier(sp)


def build_terminal_rig():
    root = bpy.data.objects.new("TerminalRig", None)
    bpy.context.collection.objects.link(root)

    term_w = 3.92
    term_h = 2.286

    # 1. Sleek dark beveled obsidian chassis
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0, 0.055, 0))
    chassis = bpy.context.active_object
    chassis.name = "TerminalChassis"
    chassis.scale = (term_w + 0.14, 0.075, term_h + 0.14)
    bpy.ops.object.transform_apply(scale=True)
    bev = chassis.modifiers.new("Bevel", "BEVEL")
    bev.width = 0.035
    bev.segments = 4
    chassis.data.materials.append(
        make_principled_mat("ChassisMat", (0.006, 0.014, 0.011, 1.0), metallic=0.85, roughness=0.20)
    )
    chassis.parent = root

    # 2. Glowing bioluminescent emerald bezel rim
    bpy.ops.mesh.primitive_cube_add(size=1.0, location=(0, 0.068, 0))
    rim = bpy.context.active_object
    rim.name = "TerminalRimGlow"
    rim.scale = (term_w + 0.165, 0.03, term_h + 0.165)
    bpy.ops.object.transform_apply(scale=True)
    rim_bev = rim.modifiers.new("Bevel", "BEVEL")
    rim_bev.width = 0.03
    rim_bev.segments = 3
    rim.data.materials.append(make_emission_mat("RimGlowMat", COL_MINT, 2.8))
    rim.parent = root

    # 3. Crisp 2K animated real Spore TUI screen plane facing -Y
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
    # Pure crisp OLED emission shader so area lights never cast grey glare onto the terminal screen!
    em = nt.nodes.new("ShaderNodeEmission")
    em.inputs["Strength"].default_value = 1.04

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

    # Hidden completely beneath stage during Act 1 & Act 6; smooth ultra-steady living hover across Acts 2-5
    kf_pos = [
        (1,    (0.0, 2.5, -5.8), (math.radians(24), 0.0, math.radians(-10)), (0.01, 0.01, 0.01)),
        (244,  (0.0, 2.2, -5.4), (math.radians(22), 0.0, math.radians(-10)), (0.01, 0.01, 0.01)),
        (278,  (0.0, 0.0, 0.08), (math.radians(0.4), 0.0, math.radians(2.8)), (1.0, 1.0, 1.0)),
        (478,  (0.0, 0.0, 0.11), (math.radians(-0.3), 0.0, math.radians(-2.4)), (1.0, 1.0, 1.0)),
        (734,  (0.0, 0.0, 0.09), (math.radians(0.3), 0.0, math.radians(2.0)), (1.0, 1.0, 1.0)),
        (960,  (0.0, 0.0, 0.12), (math.radians(-0.3), 0.0, math.radians(-2.2)), (1.0, 1.0, 1.0)),
        (1152, (0.0, 0.0, 0.09), (math.radians(0.2), 0.0, math.radians(1.6)), (1.0, 1.0, 1.0)),
        (1188, (0.0, 2.6, -5.6), (math.radians(-20), 0.0, math.radians(10)), (0.01, 0.01, 0.01)),
        (1350, (0.0, 3.0, -5.8), (math.radians(-22), 0.0, math.radians(12)), (0.01, 0.01, 0.01)),
    ]
    for f, loc, rot, sc in kf_pos:
        root.location = loc
        root.rotation_euler = Euler(rot, "XYZ")
        root.scale = sc
        root.keyframe_insert("location", frame=f)
        root.keyframe_insert("rotation_euler", frame=f)
        root.keyframe_insert("scale", frame=f)
    set_bezier(root)
    return root


def add_hud_plane(name, png_path, cam, fade_keys):
    """Creates a camera-locked 16:9 transparent RGBA HUD overlay plane strictly in front of 3D scene."""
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
    em.inputs["Strength"].default_value = 1.12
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

    for fc in get_fcurves(nt.animation_data):
        for kp in fc.keyframe_points:
            kp.interpolation = "BEZIER"
            kp.handle_left_type = "AUTO_CLAMPED"
            kp.handle_right_type = "AUTO_CLAMPED"

    return plane


def build_camera_and_huds():
    bpy.ops.object.camera_add(location=(0.0, -9.2, 0.85))
    cam = bpy.context.active_object
    cam.name = "MainCamera"
    cam.data.lens = 50.0
    cam.data.sensor_width = 36.0
    cam.data.clip_start = 0.05
    cam.data.clip_end = 100.0
    cam.data.dof.use_dof = False
    bpy.context.scene.camera = cam

    # Animated camera target: aims at mascot stage during Acts 1 & 6, terminal center during Acts 2-5!
    target = bpy.data.objects.new("CamTarget", None)
    bpy.context.collection.objects.link(target)
    tgt_keys = [
        (1,    (0.0, 0.90, -0.35)),
        (245,  (0.0, 0.90, -0.35)),
        (278,  (0.0, 0.00,  0.10)),
        (1152, (0.0, 0.00,  0.10)),
        (1192, (0.0, 0.90, -0.30)),
        (1350, (0.0, 0.90, -0.30)),
    ]
    for f, loc in tgt_keys:
        target.location = loc
        target.keyframe_insert("location", frame=f)
    set_bezier(target)

    track = cam.constraints.new(type="TRACK_TO")
    track.target = target
    track.track_axis = "TRACK_NEGATIVE_Z"
    track.up_axis = "UP_Y"

    # Silky 45-second cinema choreography
    cam_keys = [
        # Act 1: Sweep cleanly across our seeding Hero Mascot + awakening Peer Swarm
        (1,    (0.00, -9.80, 1.05)),
        (125,  (-1.35, -8.80, 0.85)),
        (245,  (1.15, -8.65, 0.72)),
        # Acts 2-5: Tack-sharp floating glass terminal framed with gentle parallax
        (280,  (-0.48, -8.05, 0.18)),
        (478,  (0.45,  -7.95, 0.16)),
        (600,  (0.18,  -7.85, 0.12)),
        (734,  (-0.24, -7.85, 0.14)),
        (960,  (0.42,  -7.92, 0.17)),
        (1152, (-0.36, -8.02, 0.18)),
        # Act 6: Pull back onto triumphant glowing Hero + 8 awake Peer Mascots beneath SPORE logo
        (1195, (0.00,  -9.20, 0.82)),
        (1350, (0.00, -10.00, 0.95)),
    ]
    for f, loc in cam_keys:
        cam.location = loc
        cam.keyframe_insert(data_path="location", frame=f)
    set_bezier(cam)

    # All 7 crisp camera-locked transparent HUD plates
    add_hud_plane("HUD_Act1A", os.path.join(HUD_DIR, "hud_act1a.png"), cam, [
        (1, 0.0), (8, 0.0), (24, 1.0), (118, 1.0), (132, 0.0),
    ])
    add_hud_plane("HUD_Act1B", os.path.join(HUD_DIR, "hud_act1b.png"), cam, [
        (1, 0.0), (134, 0.0), (148, 1.0), (238, 1.0), (254, 0.0),
    ])
    add_hud_plane("HUD_Act2", os.path.join(HUD_DIR, "hud_act2.png"), cam, [
        (1, 0.0), (266, 0.0), (282, 1.0), (468, 1.0), (480, 0.0),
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
        (1, 0.0), (1176, 0.0), (1198, 1.0), (1350, 1.0),
    ])


def main():
    clear_scene()
    setup_world_and_render()
    build_stage_and_lights()
    build_mascot_swarm_world()
    build_floating_spores()
    build_terminal_rig()
    build_camera_and_huds()

    bpy.ops.wm.save_as_mainfile(filepath=OUT_BLEND)
    print(f"[spore-video] Saved Blender project -> {OUT_BLEND}")

    if os.environ.get("SPORE_PREVIEW_ONLY") == "1":
        scene = bpy.context.scene
        if hasattr(scene.render.image_settings, "media_type"):
            scene.render.image_settings.media_type = "IMAGE"
        scene.render.image_settings.file_format = "PNG"
        for f in (52, 170, 320, 455, 570, 700, 895, 1080, 1270):
            scene.frame_set(f)
            scene.render.filepath = os.path.join(MEDIA_DIR, f"preview_{f:04d}.png")
            bpy.ops.render.render(write_still=True)
        print("[spore-video] Rendered 9 preview keyframes across all 6 acts!")
        return

    print(f"[spore-video] Rendering 1350 frames (45s @ 30fps) -> {OUT_MP4} ...")
    bpy.ops.render.render(animation=True)
    print(f"[spore-video] COMPLETE -> {OUT_MP4}")


if __name__ == "__main__":
    main()
