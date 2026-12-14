## Overall architecture

```mermaid
flowchart TD
    U[User] --> A[Agent runtime]
    A --> P[LLM provider]

    P -->|Text or tool request| A
    A -->|Tool result| P

    A --> H[Harness instructions]
    A --> S[Skills]
    A --> T[Local tools]
    A --> C[Conversation state]

    H --> A
    S --> A
    T --> A
    C --> A
```

The project is the **harness configuration and skill catalog**. It does not contain the agent runtime or LLM network client.

## Claude Code flow

```mermaid
flowchart TD
    P[Provisioning script] -->|Installs| C[Claude Code]
    P -->|Skills add| SK[Claude skills]
    P -->|Plugins| PL[Claude plugins]

    U[User prompt] --> C
    SK --> C
    PL --> C
    PR[Project instructions] --> C
    CT[Filesystem and terminal context] --> C

    C -->|Chat request| API[Anthropic API]
    API -->|Text or tool calls| C
    C -->|Execute tool| F[Local files and commands]
    F -->|Tool result| C
    C -->|Continue conversation| API
    API -->|Final response| U
```

Claude Code:

- Owns authentication.
- Reads project instructions and skills.
- Constructs provider requests.
- Defines and executes tools.
- Sends tool results back to the model.
- Repeats the conversation until the task is complete.

The provisioning script only installs Claude Code, the skills, plugins, and supporting applications. It does not send prompts or make Anthropic API requests.

## Pi flow

```mermaid
flowchart TD
    P[Provisioning script] -->|Installs| PI[Pi agent runtime]
    P -->|Skills add| SK[Pi skills]
    P -->|Installs extensions| EX[Pi extensions]

    U[User prompt] --> PI
    SK --> PI
    EX --> PI
    PR[Project instructions] --> PI
    CT[Filesystem and terminal context] --> PI

    PI --> PA[Provider adapter or extension]
    PA --> AZ[Multiple possible LLM providers]
    AZ -->|Response| PA
    PA -->|Text or tool calls| PI
    PI -->|Execute tool| F[Local files and commands]
    F -->|Tool result| PI
    PI -->|Continue conversation| PA
```

Pi is provider-neutral. Extensions add provider support, authentication, and complementary capabilities such as memory or web access.

The provisioning script explicitly installs an OAuth extension, free-provider support, and an automatic provider-selection mechanism:

```mermaid
flowchart LR
    PI[Pi] --> OA[OAuth provider extension]
    PI --> PF[Free provider extension]
    PI --> AU[Automatic provider selection]
```

No single provider is hard-coded by this repository.

## GitHub Copilot flow

This repository does not implement or configure a Copilot LLM transport.

```mermaid
flowchart TD
    U[User] --> VS[VS Code / Copilot UI]
    VS --> CP[Copilot runtime]
    CP --> GP[GitHub-hosted provider]
    GP -->|Response| CP
    CP -->|Tool or response| VS
```

Copilot SDK or Copilot CLI usage in a separate application would follow that runtime's authentication mechanism. This repository's skill files may be readable by Copilot, but the provisioning scripts do not configure Copilot itself.

## GitHub API interaction

The skill synchronization script is separate from the LLM system:

```mermaid
sequenceDiagram
    participant JS as sync-skills.js
    participant GH as GitHub CLI
    participant API as GitHub API
    participant FS as skills/ directory

    JS->>GH: gh auth token
    GH-->>JS: GitHub OAuth credential
    JS->>API: GET repository branch
    API-->>JS: Commit and tree
    JS->>API: GET each skill blob
    API-->>JS: Skill contents
    JS->>FS: Write SKILL.md and references
```

This authenticates to GitHub, not to Claude or Copilot.

## How a complete request is assembled

```mermaid
sequenceDiagram
    participant User
    participant Runtime as Agent runtime
    participant Harness as Instructions and skills
    participant Provider as LLM provider
    participant Tools as Local tools

    User->>Runtime: Request
    Runtime->>Harness: Load applicable instructions
    Harness-->>Runtime: System prompt and skills
    Runtime->>Provider: Prompt, context, and tool definitions
    Provider-->>Runtime: Text or tool call
    Runtime->>Tools: Execute tool call
    Tools-->>Runtime: Output
    Runtime->>Provider: Tool result
    Provider-->>Runtime: Final text
    Runtime-->>User: Result
```

## Separation of concerns

```mermaid
flowchart TD
    subgraph Harness
        I[Project instructions]
        S[Skills]
        SC[Skill synchronization]
        PT[Provisioning scripts]
    end

    subgraph Runtime
        R[Agent orchestration]
        M[Conversation state]
        TM[Tool registry]
        AU[Authentication]
    end

    subgraph Providers
        AN[Anthropic]
        CP[Copilot]
        OA[OpenAI-compatible services]
        GW[Company gateway]
        LC[Local models]
    end

    PT --> R
    I --> R
    S --> R
    R --> TM
    R --> AU
    AU --> AN
    AU --> CP
    AU --> OA
    AU --> GW
    AU --> LC
```

## The key distinction

- **Claude Code/Pi/Copilot** are agent runtimes.
- **Anthropic/Copilot/OpenAI-compatible services** are LLM providers.
- **Skills** are instructions supplied to the runtime.
- **Provisioning scripts** install and combine these components.
- **The harness** itself does not perform authentication or make model requests.

This approach works because it puts provider/authentication behind the agent runtime, while keeping the harness provider-neutral.