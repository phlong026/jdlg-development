from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from PIL import Image

from harness import digest, read, write
import finish_replay as replay
from test_finish_audit import contract, reply


SHOT = "R-V1-J1"


def freeze(folder, prepared, change=None):
    folder.mkdir()
    (folder/"contracts").mkdir()
    (folder/"masks").mkdir()
    white = folder/(SHOT+".png")
    Image.new("RGB", (40, 30), (190, 190, 190)).save(white)
    c = contract()
    c.update(shot="R", sequence=1, version="finish-contract-v2" if prepared else "finish-contract-v1",
             camera=dict(Eye=[0, 0, 1], Look=[1, 1, 1], FOV=90))
    hashes = {}
    for k, identifier in enumerate(["F-1", "F-2", "W-1"]):
        m = Image.new("L", (40, 30))
        m.paste(255, (10*k, 0, 10*k + 10, 30))
        p = folder/"masks"/(SHOT+"__"+identifier+".png")
        m.save(p)
        hashes[identifier] = digest(p)
        if k < 2:
            c["components"][k].update(box=[25*k, 0, 25*(k+1), 100], fraction=.25)
            if prepared:
                c["components"][k].update(
                    scope="fragment" if k else "identifiable", rooms=["R"], contacts=[],
                    occluded_fraction=.2, touches_frame=True,
                    surface=dict(parts={"side" if k else "other": 300},
                                 near_clipped=False, neighbors={}))
    if change:
        change(c)
    write(folder/"contracts"/(SHOT+".json"), c)
    row = dict(id=SHOT, room="R", label=c["label"], sequence=1, camera=c["camera"],
               subjects=["desk"], parts=c["required_ids"], source="R", portal=None,
               whitebox_sha256=digest(white), contract_sha256=digest(folder/"contracts"/(SHOT+".json")))
    job = dict(id=SHOT, whitebox=white.name, whitebox_sha256=digest(white),
               contract_sha256=row["contract_sha256"])
    write(folder/(SHOT+".json"), job)
    row["job_sha256"] = digest(folder/(SHOT+".json"))
    if prepared:
        row["mask_sha256"] = hashes
    write(folder/"batch.json", dict(version="finish-control-v1", rows=[row], count=1,
                                    review_sha256="a"*64, style=c["style"]))
    if not prepared:
        image = folder/(SHOT+"-result.png")
        Image.new("RGB", (40, 30), (120, 120, 120)).save(image)
        write(folder/(SHOT+"-receipt.json"),
              dict(id=SHOT, state="generated", job_sha256=row["job_sha256"], file=image.name,
                   whitebox_sha256=digest(white), output_sha256=digest(image)))
        result = reply()
        result["components"][1].update(visible="unknown", status="unknown")
        resolved = dict(version="finish-audit-v1", shot=SHOT, label="initial", result=result,
                        contract_sha256=row["contract_sha256"], whitebox_sha256=digest(white),
                        image=image.name, image_sha256=digest(image), decision="review")
        base = folder/(SHOT+"-audit.json")
        write(base, resolved)
        resolved.update(version="partial-evidence-v1", base_audit=base.name, label="resolved",
                        base_audit_sha256=digest(base), focused=[])
        record = folder/(SHOT+"-resolved-audit.json")
        write(record, resolved)
        write(folder/(SHOT+"-followup-plan.json"),
              dict(shot=SHOT, decision="review", image=image.name, image_sha256=digest(image),
                   contract_sha256=row["contract_sha256"], resolved_audit_sha256=digest(record)))
    return digest(folder/"batch.json")


class FinishReplay(unittest.TestCase):
    def test_replay_geometry_uses_another_view_for_inventory_only(self):
        from finish_replay import capture_action
        item = dict(capture_request=dict(type="additional_whitebox_shot"),
                    surface={"parts":{"jamb_a":12}}, current_review={"present":"confirmed"})
        found = dict(status="confirmed",confirmed=["other"])
        self.assertEqual(capture_action("shot",item,found), "check_other_view")
        self.assertEqual(capture_action("other",item,found), "capture")
        self.assertEqual(capture_action("shot",item,dict(found,status="conflict")), "capture")
        self.assertEqual(capture_action("shot",dict(item,capture_request={}),found), "source")

    def test_incomplete_capture_request_never_publishes_a_replay(self):
        with self.assertRaises(ValueError):
            replay.replay(self.old,self.original,self.new,self.prepared,self.tool,self.out,
                          capture_source=self.root)
        self.assertFalse(self.out.exists())

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.old, self.new = self.root/"old", self.root/"new"
        self.out = self.root/"report"
        self.original = freeze(self.old, False)
        self.prepared = freeze(self.new, True)
        self.tool = self.root/"projection"
        self.tool.write_bytes(b"projection binary")
        for target, value in (("codex_image.verify", None),
                              ("finish_audit.projection_check", dict(
                                  samples=12, after=.9, after_chance=.2, after_lift=.7,
                                  aspect_changed=False))):
            active = patch(target, return_value=value)
            active.start()
            self.addCleanup(active.stop)

    def run_replay(self):
        return replay.replay(self.old, self.original, self.new, self.prepared, self.tool, self.out)

    def test_preserves_history_recomputes_gate_and_never_accepts(self):
        before = digest(self.old/(SHOT+"-resolved-audit.json"))
        with patch("finish_audit._vision") as model, patch("codex_image.generate") as image:
            report = self.run_replay()
        model.assert_not_called()
        image.assert_not_called()
        self.assertEqual(read(self.out/"report.json"), report)
        shot = report["shots"][0]
        self.assertEqual((shot["historical_decision"], shot["decision"]), ("review", "pass"))
        self.assertTrue(shot["gate"]["view_compatible"])
        self.assertFalse(shot["gate"]["full_evidence"])
        self.assertEqual(report["ledger"]["F-2"]["status"], "unknown")
        self.assertEqual(report["summary"]["mask_count"], 3)
        self.assertEqual(before, digest(self.old/(SHOT+"-resolved-audit.json")))
        self.assertFalse(list(self.out.glob("*accepted*")))
        plan = read(self.out/(SHOT+"-followup-plan.json"))
        self.assertIsNone(plan["items"][0]["redraw_option"])
        self.assertEqual(plan["resolved_audit_sha256"], digest(self.out/(SHOT+"-resolved-audit.json")))
        with self.assertRaises(ValueError):
            self.run_replay()

    def test_changed_camera_component_or_task_rejected_even_with_valid_batch_digest(self):
        for k, change in enumerate((
                lambda c: c["camera"].update(FOV=72),
                lambda c: c["components"][0].update(kind="bed"),
                lambda c: c.update(required_ids=["F-2"]))):
            with self.subTest(k=k):
                self.new = self.root/("different"+str(k))
                self.prepared = freeze(self.new, True, change)
                with self.assertRaises(ValueError):
                    self.run_replay()
                self.assertFalse(self.out.exists())

    def test_mismatched_mask_or_historical_evidence_cannot_publish_partial_report(self):
        for path in (self.old/"masks"/(SHOT+"__W-1.png"), self.new/"masks"/(SHOT+"__F-2.png"),
                     self.old/(SHOT+"-result.png"), self.old/(SHOT+"-audit.json"),
                     self.old/(SHOT+"-resolved-audit.json"), self.new/(SHOT+".png")):
            with self.subTest(path=path):
                original = path.read_bytes()
                path.write_bytes(original+b" ")
                with self.assertRaises(ValueError):
                    self.run_replay()
                self.assertFalse(self.out.exists())
                path.write_bytes(original)

    def test_output_inside_either_source_is_rejected(self):
        for folder in (self.old, self.new):
            self.out = folder/"new"
            with self.assertRaises(ValueError):
                self.run_replay()
            self.assertFalse(self.out.exists())

    def local_edit(self, current=False):
        row = read(self.old/"batch.json")["rows"][0]
        source = self.old/(SHOT+"-result.png")
        edit = self.old/(SHOT+"-local-corrected.png")
        Image.new("RGB", (40, 30), (91, 94, 96)).save(edit)
        attempt = self.old/"local-corrections"/SHOT
        attempt.mkdir(parents=True)
        raw = attempt/source.name
        Image.new("RGB", (40, 30), (91, 110, 90)).save(raw)
        job = attempt/(SHOT+".json")
        write(job, dict(id=SHOT))
        receipt = attempt/(SHOT+"-receipt.json")
        write(receipt, dict(id=SHOT, job_sha256=digest(job), file=raw.name,
                            whitebox_sha256=row["whitebox_sha256"], output_sha256=digest(raw)))
        write(self.old/(SHOT+"-local-correction.json"),
              dict(shot=SHOT, version="local-supplemental-correction-v1",
                   source_image=source.name, source_sha256=digest(source),
                   output_file=edit.name, output_sha256=digest(edit),
                   source_whitebox_sha256=row["whitebox_sha256"],
                   contract_sha256=row["contract_sha256"],
                   raw_generated_file=raw.relative_to(self.old).as_posix(),
                   raw_generated_sha256=digest(raw), job_sha256=digest(job),
                   receipt_sha256=digest(receipt)))
        prefix = SHOT + ("-local-corrected" if current else "")
        for suffix in ("-audit.json", "-resolved-audit.json", "-followup-plan.json"):
            path = self.old/(prefix+suffix)
            record = read(self.old/(SHOT+suffix))
            record.update(image=edit.name, image_sha256=digest(edit))
            if current and suffix != "-followup-plan.json":
                record.update(structural_check={"pass": False, "reasons": ["missing_edge"]})
                if suffix == "-audit.json":
                    record["label"] = "local-corrected"
                else:
                    record.update(review_scope="local-corrected",
                                  violations=[dict(code="deterministic_structural_check_failed",
                                                   component_id="F-2", blocking=False)])
            if "base_audit_sha256" in record:
                record["base_audit"] = prefix+"-audit.json"
                record["base_audit_sha256"] = digest(self.old/record["base_audit"])
            if "resolved_audit_sha256" in record:
                record["resolved_audit_sha256"] = digest(self.old/(prefix+"-resolved-audit.json"))
            if not current:
                path.unlink()
            write(path, record)
        if current:
            archive = self.old/"partial"/prefix
            archive.mkdir(parents=True)
            for suffix, name in (("-resolved-audit.json", "resolution.json"),
                                 ("-followup-plan.json", "followup-plan.json")):
                (archive/name).write_bytes((self.old/(prefix+suffix)).read_bytes())
        return raw, edit, receipt

    def test_historical_local_edit_checked_against_raw_and_approved_versions(self):
        raw, edit, receipt = self.local_edit()
        for path in (raw, edit, receipt):
            with self.subTest(path=path):
                original = path.read_bytes()
                path.write_bytes(original+b" ")
                with self.assertRaises(ValueError):
                    self.run_replay()
                self.assertFalse(self.out.exists())
                path.write_bytes(original)
        self.assertEqual(self.run_replay()["shots"][0]["image_sha256"], digest(edit))

    def test_current_local_record_takes_precedence_and_keeps_structural_veto(self):
        _, edit, _ = self.local_edit(current=True)
        shot = self.run_replay()["shots"][0]
        self.assertEqual(shot["image_sha256"], digest(edit))
        self.assertEqual(shot["historical_decision"], "review")
        self.assertEqual(shot["decision"], "review")
        self.assertFalse(shot["gate"]["view_compatible"])
        self.assertFalse(shot["gate"]["full_evidence"])
        self.assertFalse(shot["gate"]["deterministic_structural_check"])
        self.assertEqual(shot["structural_check"]["reasons"], ["missing_edge"])
        self.assertEqual(shot["violations"][0]["code"], "deterministic_structural_check_failed")

    def test_incomplete_current_local_evidence_never_falls_back_to_original(self):
        _, _, receipt = self.local_edit(current=True)
        prefix = SHOT+"-local-corrected"
        for path in (self.old/(prefix+"-audit.json"), self.old/(prefix+"-resolved-audit.json"),
                     self.old/(prefix+"-followup-plan.json"), self.old/"partial"/prefix/"resolution.json",
                     self.old/"partial"/prefix/"followup-plan.json", receipt):
            with self.subTest(path=path):
                original = path.read_bytes()
                path.unlink()
                with self.assertRaises(ValueError):
                    self.run_replay()
                self.assertFalse(self.out.exists())
                path.write_bytes(original)

    def test_structural_failure_is_applied_independently_of_file_naming(self):
        record = self.old/(SHOT+"-resolved-audit.json")
        plan = self.old/(SHOT+"-followup-plan.json")
        data = read(record)
        data.update(structural_check={"pass": False, "reasons": ["no_update"]}, decision="pass")
        record.unlink()
        write(record, data)
        data = read(plan)
        data.update(resolved_audit_sha256=digest(record), decision="pass")
        plan.unlink()
        write(plan, data)
        shot = self.run_replay()["shots"][0]
        self.assertEqual(shot["historical_decision"], "pass")
        self.assertEqual(shot["decision"], "review")
        self.assertFalse(shot["gate"]["view_compatible"])
        self.assertFalse(shot["gate"]["full_evidence"])

    def test_archive_disagreement_cannot_be_hidden_by_rewriting_current_plan(self):
        copy = self.old/"partial"/SHOT/"resolution.json"
        copy.parent.mkdir(parents=True)
        copy.write_bytes((self.old/(SHOT+"-resolved-audit.json")).read_bytes()+b" ")
        with self.assertRaisesRegex(ValueError, "evidence"):
            self.run_replay()
        self.assertFalse(self.out.exists())
