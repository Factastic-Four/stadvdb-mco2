const normalizeStatus = (value) =>
  String(value ?? '').toLowerCase().replace(/[^a-z0-9]/g, '')

const findProject = async ({ github, owner, projectNumber }) => {
  const result = await github.graphql(`
    query LifecycleProject($owner: String!, $number: Int!) {
      organization(login: $owner) {
        projectV2(number: $number) {
          id
          title
          fields(first: 100) {
            nodes {
              ... on ProjectV2SingleSelectField {
                id
                name
                options {
                  id
                  name
                }
              }
            }
          }
        }
      }
    }
  `, {
    owner,
    number: projectNumber
  })

  const project = result.organization?.projectV2
  if (!project)
    throw new Error(`Project #${projectNumber} was not found for ${owner}.`)

  return project
}

const findStatusOption = (project, targetStatus) => {
  // The project query only spreads `... on ProjectV2SingleSelectField`, so every
  // other field kind (Title, Assignees, Labels, iteration fields, ...) comes
  // back as an empty `{}` node -- truthy but without a `name`.
  const statusField = project.fields.nodes.find(
    (field) => field?.name && normalizeStatus(field.name) === 'status'
  )
  const statusOption = statusField?.options.find(
    (option) => normalizeStatus(option.name) === normalizeStatus(targetStatus)
  )

  if (!statusField || !statusOption) {
    throw new Error(
      `Project "${project.title}" needs a Status option named "${targetStatus}".`
    )
  }

  return { statusField, statusOption }
}

const findProjectItem = async ({ github, issueNodeId, projectId }) => {
  const result = await github.graphql(`
    query LifecycleProjectItem($content: ID!) {
      node(id: $content) {
        ... on Issue {
          projectItems(first: 100) {
            nodes {
              id
              project {
                id
              }
            }
          }
        }
      }
    }
  `, {
    content: issueNodeId
  })

  return result.node.projectItems.nodes.find(
    (item) => item.project.id === projectId
  )
}

const addProjectItem = async ({ github, issueNodeId, projectId }) => {
  const result = await github.graphql(`
    mutation AddLifecycleProjectItem($project: ID!, $content: ID!) {
      addProjectV2ItemById(input: { projectId: $project, contentId: $content }) {
        item {
          id
        }
      }
    }
  `, {
    project: projectId,
    content: issueNodeId
  })

  return result.addProjectV2ItemById.item
}

const updateProjectItem = async ({ github, project, item, statusField, statusOption }) => {
  await github.graphql(`
    mutation SetLifecycleProjectStatus(
      $project: ID!
      $item: ID!
      $field: ID!
      $option: String!
    ) {
      updateProjectV2ItemFieldValue(input: {
        projectId: $project
        itemId: $item
        fieldId: $field
        value: { singleSelectOptionId: $option }
      }) {
        projectV2Item {
          id
        }
      }
    }
  `, {
    project: project.id,
    item: item.id,
    field: statusField.id,
    option: statusOption.id
  })
}

const syncProjectStatus = async ({
  github,
  issueNodeId,
  issueNumber,
  owner,
  projectNumber: projectNumberInput,
  targetStatus
}) => {
  const projectNumber = Number.parseInt(projectNumberInput, 10)
  if (!Number.isInteger(projectNumber))
    throw new Error('PROJECT_NUMBER must be a valid integer.')

  const project = await findProject({ github, owner, projectNumber })
  const { statusField, statusOption } = findStatusOption(project, targetStatus)
  let item = await findProjectItem({ github, issueNodeId, projectId: project.id })

  if (!item)
    item = await addProjectItem({ github, issueNodeId, projectId: project.id })

  await updateProjectItem({ github, project, item, statusField, statusOption })
  console.log(
    `Issue #${issueNumber} moved to ${statusOption.name} on project "${project.title}".`
  )
}

module.exports = {
  normalizeStatus,
  syncProjectStatus
}
