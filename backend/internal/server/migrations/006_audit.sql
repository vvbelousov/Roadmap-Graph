CREATE TABLE roadmap_audit(id INTEGER PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL, resource TEXT NOT NULL, resource_id TEXT NOT NULL, recorded_at TEXT NOT NULL);

CREATE TRIGGER audit_projects_insert
AFTER INSERT ON projects
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'insert', 'projects', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_projects_update
AFTER UPDATE OF name,slug,description,color,icon,sort_order ON projects WHEN OLD.name IS NOT NEW.name OR OLD.slug IS NOT NEW.slug OR OLD.description IS NOT NEW.description OR OLD.color IS NOT NEW.color OR OLD.icon IS NOT NEW.icon OR OLD.sort_order IS NOT NEW.sort_order
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'update', 'projects', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_projects_delete
AFTER DELETE ON projects
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'delete', 'projects', OLD.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_milestones_insert
AFTER INSERT ON milestones
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'insert', 'milestones', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_milestones_update
AFTER UPDATE OF project_id,title,description,milestone_type,version,planned_date,completed_date,status,owner,external_url ON milestones WHEN OLD.project_id IS NOT NEW.project_id OR OLD.title IS NOT NEW.title OR OLD.description IS NOT NEW.description OR OLD.milestone_type IS NOT NEW.milestone_type OR OLD.version IS NOT NEW.version OR OLD.planned_date IS NOT NEW.planned_date OR OLD.completed_date IS NOT NEW.completed_date OR OLD.status IS NOT NEW.status OR OLD.owner IS NOT NEW.owner OR OLD.external_url IS NOT NEW.external_url
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'update', 'milestones', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_milestones_delete
AFTER DELETE ON milestones
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'delete', 'milestones', OLD.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_dependencies_insert
AFTER INSERT ON dependencies
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'insert', 'dependencies', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_dependencies_update
AFTER UPDATE OF prerequisite_milestone_id,dependent_milestone_id,dependency_type ON dependencies WHEN OLD.prerequisite_milestone_id IS NOT NEW.prerequisite_milestone_id OR OLD.dependent_milestone_id IS NOT NEW.dependent_milestone_id OR OLD.dependency_type IS NOT NEW.dependency_type
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'update', 'dependencies', NEW.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

CREATE TRIGGER audit_dependencies_delete
AFTER DELETE ON dependencies
BEGIN
  INSERT INTO roadmap_audit(actor, action, resource, resource_id, recorded_at)
  VALUES(roadmap_actor(), 'delete', 'dependencies', OLD.id, strftime('%Y-%m-%dT%H:%M:%fZ','now'));
END;

INSERT INTO schema_migrations VALUES(6);
