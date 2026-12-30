create table projects (
  id integer primary key not null,
  name varchar(255) not null
);

create table org (
  id integer primary key not null,
  project_id integer,
  constraint old_project_fk foreign key (project_id) references projects(id)
);
