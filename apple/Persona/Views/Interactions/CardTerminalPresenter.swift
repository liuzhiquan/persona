import SwiftUI

/// The terminal a card's View Terminal brought up, held by the page under the cards, not by the card (#38698). A card
/// goes and comes while its terminal is up: the hub withdraws a terminal's question when the session stops reading as
/// blocked and makes it again from the next read (a new dialog revision is a new card), the question is answered, or the
/// assistant's pager moves on. A cover on the card went with it, seconds after it came up. The page's stays until its ✕ or
/// a drag down (a session that ended or a terminal that can't be read says so in it, #4328), or until the page goes.
@MainActor @Observable final class CardTerminalPresenter {
    /// The session whose terminal is up; nil: none.
    var shown: Shown?

    struct Shown: Identifiable, Hashable {
        let key: SessionKey
        var id: SessionKey { key }
    }

    func open(_ key: SessionKey) { shown = Shown(key: key) }

    func close() { shown = nil }

    /// `key`'s terminal as a card's View Terminal sets it: true brings it up over the page.
    func shows(_ key: SessionKey) -> Binding<Bool> {
        Binding(get: { self.shown?.key == key }, set: { up in
            if up { self.open(key) } else if self.shown?.key == key { self.close() }
        })
    }
}

extension EnvironmentValues {
    /// The page's card terminal (`cardTerminalHost`). Nil where no page holds one: the card brings its terminal up itself.
    @Entry var cardTerminalPresenter: CardTerminalPresenter? = nil
}

extension View {
    /// The page holds its cards' terminal (`CardTerminalPresenter`): it comes up over the page and stays while the card under it
    /// changes.
    func cardTerminalHost(_ terminal: CardTerminalPresenter) -> some View {
        modifier(CardTerminalHost(terminal: terminal))
    }
}

private struct CardTerminalHost: ViewModifier {
    @Bindable var terminal: CardTerminalPresenter

    func body(content: Content) -> some View {
        content
            .environment(\.cardTerminalPresenter, terminal)
            .fullScreenCover(item: $terminal.shown) { shown in
                TerminalCover(key: shown.key).presentationBackground(.clear)
            }
    }
}
